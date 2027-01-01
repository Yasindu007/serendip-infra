package localpath

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/providers/kubernetes"
)

// Moving a stopped service's volumes to another machine (spec 041 T009). A
// local volume can't leave its machine, so new ones are made on the other,
// and the claims, whose names the service knows, are given those.
//
// A claim's volume can't be changed, so the claim is made again with the
// same name, labels and annotations. Between its deletion and that, nobody
// may take it for a new, empty one: a service that's set up then would start
// with no data, and the Secrets service would make itself new keys. So
// before any claim is deleted,
//   - both volumes are set to outlive their claims, and the new ones are
//     reserved for the claims' names: a claim of that name made by anyone
//     gets the copy, never an empty volume;
//   - the new volume holds what its claim was, and which way the switch
//     goes, so FinishSwitches can end it from the cluster alone.

const (
	// moveLabel is on everything of a move under way, with the service.
	moveLabel = "serendip.dev/move"
	// keptLabel is on a volume a move left, with the service.
	keptLabel = "serendip.dev/old-volume-of"
	// copyNote is on a kept volume that's a failed move's copy.
	copyNote = "serendip.dev/failed-copy"
	// journalNote holds a journal, on the new volume.
	journalNote = "serendip.dev/move-journal"
	// towardsNote is "new" or "old": where the switch goes.
	towardsNote = "serendip.dev/move-towards"
	// usedNote is on a new volume the service may have started on.
	usedNote = "serendip.dev/move-used"

	towardsNew = "new"
	towardsOld = "old"

	stagedPrefix = "serendip-move-"
	moveImage    = "docker.io/restic/restic:0.20.0" // a shell, tar and sha256sum; the cluster has it from the backup
	moveBox      = "mover"
	podFrom      = "from"
	podTo        = "to"
	podImages    = "images"
	// moveMaxAge ends a mover pod that was forgotten.
	moveMaxAge = 8 * time.Hour
	// moveSpare is the disk room that has to be left after a copy, besides
	// a tenth of it.
	moveSpare = 1 << 30
	// finishLimit is how long FinishSwitches waits for the cluster.
	finishLimit = 2 * time.Minute

	pvsPath = "/api/v1/persistentvolumes"
)

var _ reconcile.VolumeMover = (*Mover)(nil)

// Mover is reconcile.VolumeMover for local-path volumes.
type Mover struct {
	client *kubernetes.Client
}

func NewMover(client *kubernetes.Client) *Mover { return &Mover{client: client} }

type claimRef struct {
	Namespace string `json:"namespace"`
	Name      string `json:"name"`
	UID       string `json:"uid"`
}

type pvView struct {
	obj      kubernetes.Object
	claim    claimRef
	policy   string
	phase    string
	machines []string // by hostname
}

type pvcView struct {
	obj    kubernetes.Object
	volume string
	class  string
	mode   string
	phase  string
}

func (c pvcView) going() bool { return c.obj.Metadata.DeletionTimestamp != "" }

// journal is what a switch needs to be finished.
type journal struct {
	Claim  kubernetes.Object `json:"claim"` // as it was, without its volume
	Old    string            `json:"old"`
	New    string            `json:"new"`
	Policy string            `json:"policy"` // the old volume's, before
}

// journaled is a journal as the cluster has it.
type journaled struct {
	journal
	towards string
	used    bool
}

func (m *Mover) pv(ctx context.Context, name string) (pvView, error) {
	obj, err := m.client.Get(ctx, pvsPath+"/"+name)
	if err != nil {
		return pvView{}, err
	}
	return pvOf(obj)
}

func pvOf(obj kubernetes.Object) (pvView, error) {
	var spec struct {
		ClaimRef *claimRef `json:"claimRef"`
		Policy   string    `json:"persistentVolumeReclaimPolicy"`
	}
	var status struct {
		Phase string `json:"phase"`
	}
	if err := errors.Join(unmarshal(obj.Spec, &spec), unmarshal(obj.Status, &status)); err != nil {
		return pvView{}, fmt.Errorf("localpath: decode volume %s: %w", obj.Metadata.Name, err)
	}
	v := pvView{obj: obj, policy: spec.Policy, phase: status.Phase}
	if spec.ClaimRef != nil {
		v.claim = *spec.ClaimRef
	}
	var err error
	v.machines, err = volumeNodes(obj)
	return v, err
}

func unmarshal(raw json.RawMessage, v any) error {
	if len(raw) == 0 {
		return nil
	}
	return json.Unmarshal(raw, v)
}

// claim reads a claim; ok is false when there's none.
func (m *Mover) claim(ctx context.Context, ns, name string) (c pvcView, ok bool, err error) {
	obj, err := m.client.Get(ctx, claimsPath(ns)+"/"+name)
	if errors.Is(err, kubernetes.ErrNotFound) {
		return c, false, nil
	}
	if err != nil {
		return c, false, fmt.Errorf("localpath: read claim %s/%s: %w", ns, name, err)
	}
	var spec struct {
		VolumeName string `json:"volumeName"`
		Class      string `json:"storageClassName"`
		Mode       string `json:"volumeMode"`
	}
	var status struct {
		Phase string `json:"phase"`
	}
	if err := errors.Join(unmarshal(obj.Spec, &spec), unmarshal(obj.Status, &status)); err != nil {
		return c, false, fmt.Errorf("localpath: decode claim %s/%s: %w", ns, name, err)
	}
	return pvcView{obj: obj, volume: spec.VolumeName, class: spec.Class, mode: spec.Mode, phase: status.Phase}, true, nil
}

// machines are the nodes' names, by the hostname volumes are pinned to.
func (m *Mover) machines(ctx context.Context) (map[string]string, error) {
	nodes, err := m.client.List(ctx, "/api/v1/nodes")
	if err != nil {
		return nil, fmt.Errorf("localpath: list nodes: %w", err)
	}
	out := map[string]string{}
	for _, n := range nodes {
		out[n.Metadata.Name] = n.Metadata.Name
	}
	for _, n := range nodes {
		if h := n.Metadata.Labels[hostnameLabel]; h != "" {
			out[h] = n.Metadata.Name
		}
	}
	return out, nil
}

// Place implements reconcile.VolumeMover.
func (m *Mover) Place(ctx context.Context, vs []reconcile.StateVolume) (reconcile.VolumePlace, error) {
	out := reconcile.VolumePlace{Found: len(vs) > 0, Local: true}
	on := map[string]bool{}
	var names map[string]string
	for _, v := range vs {
		c, ok, err := m.claim(ctx, v.Partition, v.Claim)
		if err != nil {
			return out, err
		}
		if !ok || c.volume == "" {
			return reconcile.VolumePlace{}, nil
		}
		pv, err := m.pv(ctx, c.volume)
		if err != nil {
			return out, fmt.Errorf("localpath: read volume %s: %w", c.volume, err)
		}
		if len(pv.machines) != 1 {
			out.Local = false
			continue
		}
		if names == nil {
			if names, err = m.machines(ctx); err != nil {
				return out, err
			}
		}
		name := names[pv.machines[0]]
		if name == "" {
			name = pv.machines[0]
		}
		on[name] = true
	}
	if out.Local && len(on) == 1 {
		out.Machine = slices.Collect(maps.Keys(on))[0]
	}
	return out, nil
}

// servicePod is what of a pod the mover reads.
type servicePod struct {
	name string
	spec podView
	// owner is what makes the pod, "" for one made by hand.
	owner string
}

func ownerOf(p kubernetes.Object) string {
	for _, o := range p.Metadata.OwnerReferences {
		if o.Controller != nil && *o.Controller {
			return o.Kind + " " + o.Name
		}
	}
	return ""
}

type podView struct {
	NodeName         string           `json:"nodeName"`
	Priority         int64            `json:"priority"`
	ImagePullSecrets []map[string]any `json:"imagePullSecrets"`
	InitContainers   []boxView        `json:"initContainers"`
	Containers       []boxView        `json:"containers"`
	Volumes          []struct {
		Name  string `json:"name"`
		Claim *struct {
			Name string `json:"claimName"`
		} `json:"persistentVolumeClaim"`
	} `json:"volumes"`
}

type boxView struct {
	Name      string `json:"name"`
	Image     string `json:"image"`
	Resources struct {
		Requests map[string]string `json:"requests"`
	} `json:"resources"`
	Mounts []struct {
		Name string `json:"name"`
		Path string `json:"mountPath"`
	} `json:"volumeMounts"`
}

// users are the running pods that use any of the claims, without the
// mover's own.
func (m *Mover) users(ctx context.Context, vs []reconcile.StateVolume) ([]servicePod, error) {
	pods, err := m.client.List(ctx, "/api/v1/namespaces/"+vs[0].Partition+"/pods")
	if err != nil {
		return nil, fmt.Errorf("localpath: list pods: %w", err)
	}
	var out []servicePod
	for _, p := range pods {
		if p.Metadata.Labels[moveLabel] != "" {
			continue
		}
		var spec podView
		var st struct {
			Phase string `json:"phase"`
		}
		if err := errors.Join(unmarshal(p.Spec, &spec), unmarshal(p.Status, &st)); err != nil {
			return nil, fmt.Errorf("localpath: decode pod %s: %w", p.Metadata.Name, err)
		}
		if st.Phase == "Succeeded" || st.Phase == "Failed" {
			continue
		}
		if uses := func(v reconcile.StateVolume) bool { return spec.has(v.Claim) }; slices.ContainsFunc(vs, uses) {
			out = append(out, servicePod{name: p.Metadata.Name, spec: spec, owner: ownerOf(p)})
		}
	}
	return out, nil
}

// UsedBytes implements reconcile.VolumeMover. It asks the service's own
// container, and answers false when that has no "du".
func (m *Mover) UsedBytes(ctx context.Context, vs []reconcile.StateVolume) (int64, bool) {
	ctx, cancel := context.WithTimeout(ctx, 3*time.Second)
	defer cancel()
	if len(vs) == 0 {
		return 0, false
	}
	pods, err := m.users(ctx, vs)
	if err != nil {
		return 0, false
	}
	var total int64
	for _, v := range vs {
		n, ok := m.usedOne(ctx, pods, v)
		if !ok {
			return 0, false
		}
		total += n
	}
	return total, true
}

func (m *Mover) usedOne(ctx context.Context, pods []servicePod, v reconcile.StateVolume) (int64, bool) {
	for _, p := range pods {
		for _, pv := range p.spec.Volumes {
			if pv.Claim == nil || pv.Claim.Name != v.Claim {
				continue
			}
			for _, c := range p.spec.Containers {
				for _, mt := range c.Mounts {
					if mt.Name != pv.Name {
						continue
					}
					out, err := m.client.Exec(ctx, v.Partition, p.name, c.Name, []string{"du", "-sk", mt.Path})
					if err != nil {
						continue
					}
					if f := strings.Fields(string(out)); len(f) > 0 {
						if kb, err := strconv.ParseInt(f[0], 10, 64); err == nil {
							return kb << 10, true
						}
					}
				}
			}
		}
	}
	return 0, false
}

func refuse(format string, args ...any) error {
	return fmt.Errorf("%w: %s", reconcile.ErrMoveRefused, fmt.Sprintf(format, args...))
}

func podsPath(ns string) string { return "/api/v1/namespaces/" + ns + "/pods" }

func movePod(service, which string) string { return stagedPrefix + which + "-" + service }

func stagedClaim(claim string) string { return stagedPrefix + claim }

// place is the one namespace of a move's volumes.
func place(mv reconcile.VolumeMove) (string, error) {
	if len(mv.Volumes) == 0 || mv.Service == "" {
		return "", errors.New("localpath: a move takes a service and its volumes")
	}
	for _, v := range mv.Volumes {
		if v.Partition != mv.Volumes[0].Partition {
			return "", fmt.Errorf("localpath: the volumes of %s are in different namespaces", mv.Service)
		}
	}
	return mv.Volumes[0].Partition, nil
}

// PrepareMove implements reconcile.VolumeMover.
func (m *Mover) PrepareMove(ctx context.Context, mv reconcile.VolumeMove) (reconcile.MoveReady, error) {
	none := reconcile.MoveReady{}
	ns, err := place(mv)
	if err != nil {
		return none, err
	}
	// What an earlier move left has to be gone: its copy is out of date.
	if js, err := m.journals(ctx, mv); err != nil {
		return none, err
	} else if len(js) > 0 {
		_, err := m.EndMove(ctx, mv)
		return reconcile.MoveReady{Waiting: "what an earlier move left is being removed"}, err
	}
	users, err := m.users(ctx, mv.Volumes)
	if err != nil {
		return none, err
	}
	if i := slices.IndexFunc(users, func(u servicePod) bool { return u.owner != users[0].owner }); i > 0 {
		return none, refuse("its volumes are also used by another pod (%s and %s)", users[0].name, users[i].name)
	}
	if err := m.room(ctx, mv, users); err != nil {
		return none, err
	}
	for _, v := range mv.Volumes {
		if err := m.stage(ctx, mv, v); err != nil {
			return none, err
		}
	}
	for _, w := range []string{podTo, podFrom, podImages} {
		if err := m.startPod(ctx, ns, mv, w, users); err != nil {
			return none, err
		}
	}
	waiting, err := m.podsReady(ctx, ns, mv)
	if err != nil || waiting != "" {
		return reconcile.MoveReady{Waiting: waiting}, err
	}
	used, err := m.number(ctx, ns, movePod(mv.Service, podFrom), `du -sk /state | cut -f1`)
	if err != nil {
		return none, err
	}
	free, err := m.number(ctx, ns, movePod(mv.Service, podTo), `df -Pk /state/`+mv.Volumes[0].Name+` | awk 'NR==2 {print $4}'`)
	if err != nil {
		return none, err
	}
	used, free = used<<10, free<<10
	if need := used + used/10 + moveSpare; free < need {
		return none, refuse("%s has %d MiB of disk free, and its files need %d MiB with something to spare", mv.To, free>>20, need>>20)
	}
	return reconcile.MoveReady{Ready: true, Bytes: used}, nil
}

// room checks that the machine has the memory and processor the service
// asks for, not counting what gives way to it.
func (m *Mover) room(ctx context.Context, mv reconcile.VolumeMove, users []servicePod) error {
	node, err := m.client.Get(ctx, "/api/v1/nodes/"+url.PathEscape(mv.To))
	if errors.Is(err, kubernetes.ErrNotFound) {
		return refuse("the cluster has no machine %s", mv.To)
	}
	if err != nil {
		return fmt.Errorf("localpath: read node %s: %w", mv.To, err)
	}
	var st struct {
		Allocatable map[string]string `json:"allocatable"`
		Conditions  []struct{ Type, Status string }
	}
	if err := unmarshal(node.Status, &st); err != nil {
		return fmt.Errorf("localpath: decode node %s: %w", mv.To, err)
	}
	if !slices.ContainsFunc(st.Conditions, func(c struct{ Type, Status string }) bool { return c.Type == "Ready" && c.Status == "True" }) {
		return refuse("%s isn't Ready", mv.To)
	}
	pods, err := m.client.List(ctx, "/api/v1/pods?fieldSelector="+url.QueryEscape("spec.nodeName="+mv.To+",status.phase!=Succeeded,status.phase!=Failed"))
	if err != nil {
		return fmt.Errorf("localpath: list the pods of %s: %w", mv.To, err)
	}
	for _, res := range []struct {
		name, what string
		scale      int64
	}{{"memory", "MiB of memory", 1}, {"cpu", "thousandths of a processor", 1000}} {
		var need, taken int64
		rank := int64(0)
		for _, u := range users {
			rank = max(rank, u.spec.Priority)
			for _, c := range u.spec.Containers {
				need += amount(c.Resources.Requests[res.name], res.scale)
			}
		}
		for _, p := range pods {
			var spec podView
			if err := unmarshal(p.Spec, &spec); err != nil {
				return fmt.Errorf("localpath: decode pod %s: %w", p.Metadata.Name, err)
			}
			if spec.Priority < rank || p.Metadata.Labels[moveLabel] != "" {
				continue
			}
			for _, c := range spec.Containers {
				taken += amount(c.Resources.Requests[res.name], res.scale)
			}
		}
		if left := amount(st.Allocatable[res.name], res.scale) - taken; need > left {
			if res.name == "memory" {
				need, left = need>>20, left>>20
			}
			return refuse("it asks for %d %s, and %s has %d left that nothing of the platform's has", need, res.what, mv.To, max(left, 0))
		}
	}
	return nil
}

func amount(q string, scale int64) int64 {
	if q == "" {
		return 0
	}
	n, err := kubernetes.ParseQuantity(q, scale)
	if err != nil {
		return 0
	}
	return n
}

// stage makes the claim of a volume's copy. It gets its volume from the pod
// that fills it.
func (m *Mover) stage(ctx context.Context, mv reconcile.VolumeMove, v reconcile.StateVolume) error {
	c, ok, err := m.claim(ctx, v.Partition, v.Claim)
	if err != nil {
		return err
	}
	if !ok || c.phase != "Bound" || c.going() {
		return refuse("its volume %s isn't there, or isn't bound", v.Name)
	}
	pv, err := m.pv(ctx, c.volume)
	if err != nil {
		return fmt.Errorf("localpath: read volume %s: %w", c.volume, err)
	}
	if by := pv.obj.Metadata.Annotations["pv.kubernetes.io/provisioned-by"]; by != provisionerName || len(pv.machines) != 1 || c.mode == "Block" {
		return refuse("its volume %s isn't one of the machine's own disk", v.Name)
	}
	name := stagedClaim(v.Claim)
	if _, ok, err := m.claim(ctx, v.Partition, name); err != nil || ok {
		return err // one that's being deleted is made again by a later pass
	}
	spec, err := withoutVolume(c.obj.Spec)
	if err != nil {
		return err
	}
	_, err = m.client.Create(ctx, claimsPath(v.Partition), kubernetes.Object{APIVersion: "v1", Kind: "PersistentVolumeClaim",
		Metadata: kubernetes.ObjectMeta{Name: name, Namespace: v.Partition,
			Labels: map[string]string{"app.kubernetes.io/managed-by": "serendip", moveLabel: mv.Service}}, Spec: spec})
	if err != nil && !conflict(err) {
		return fmt.Errorf("localpath: make the claim %s: %w", name, err)
	}
	return nil
}

func withoutVolume(spec json.RawMessage) (json.RawMessage, error) {
	var s map[string]json.RawMessage
	if err := json.Unmarshal(spec, &s); err != nil {
		return nil, fmt.Errorf("localpath: decode a claim: %w", err)
	}
	delete(s, "volumeName")
	return json.Marshal(s)
}

func conflict(err error) bool {
	se, ok := errors.AsType[*kubernetes.StatusError](err)
	return ok && se.Code == http.StatusConflict
}

type object = map[string]any

// startPod starts one of a move's pods, unless it's there. from and to hold
// the volumes; images only has the service's images fetched, so the service
// doesn't wait for them while it's stopped.
func (m *Mover) startPod(ctx context.Context, ns string, mv reconcile.VolumeMove, which string, users []servicePod) error {
	name := movePod(mv.Service, which)
	if _, err := m.client.Get(ctx, podsPath(ns)+"/"+name); err == nil {
		return nil
	} else if !errors.Is(err, kubernetes.ErrNotFound) {
		return fmt.Errorf("localpath: read pod %s: %w", name, err)
	}
	node := mv.To
	security := object{"allowPrivilegeEscalation": false, "readOnlyRootFilesystem": true, "runAsUser": 0,
		"capabilities": object{"drop": []string{"ALL"}, "add": []string{"CHOWN", "DAC_OVERRIDE", "FOWNER", "FSETID"}}}
	box := object{"name": moveBox, "image": moveImage, "command": []string{"sh", "-c", `trap 'exit 0' TERM; while :; do sleep 1; done`},
		"securityContext": security, "resources": object{"requests": object{"cpu": "10m", "memory": "32Mi"}, "limits": object{"memory": "256Mi"}}}
	var volumes, mounts []object
	for _, v := range mv.Volumes {
		claim := stagedClaim(v.Claim)
		if which == podFrom {
			claim = v.Claim
		}
		mounts = append(mounts, object{"name": v.Name, "mountPath": "/state/" + v.Name, "readOnly": which == podFrom})
		volumes = append(volumes, object{"name": v.Name, "persistentVolumeClaim": object{"claimName": claim, "readOnly": which == podFrom}})
	}
	box["volumeMounts"] = mounts
	boxes := []object{box}
	spec := object{}
	switch which {
	case podFrom:
		node = mv.From
		security["capabilities"] = object{"drop": []string{"ALL"}, "add": []string{"DAC_READ_SEARCH"}}
	case podImages:
		volumes, boxes = nil, nil
		for _, img := range imagesOf(users) {
			// No image has this command, so nothing of it runs; the machine
			// has to fetch the image before it finds out.
			boxes = append(boxes, object{"name": "image-" + strconv.Itoa(len(boxes)), "image": img, "command": []string{"/serendip-only-fetches-this-image"},
				"securityContext": object{"allowPrivilegeEscalation": false, "capabilities": object{"drop": []string{"ALL"}}}})
		}
		if len(boxes) == 0 {
			return nil
		}
		if len(users) > 0 {
			spec["imagePullSecrets"] = users[0].spec.ImagePullSecrets
		}
	}
	maps.Copy(spec, object{
		"restartPolicy": "Never", "automountServiceAccountToken": false, "enableServiceLinks": false,
		"terminationGracePeriodSeconds": 1, "activeDeadlineSeconds": int64(moveMaxAge / time.Second),
		"securityContext": object{"seccompProfile": object{"type": "RuntimeDefault"}},
		"containers":      boxes, "volumes": volumes,
		// It goes to one machine, whatever keeps other work off that.
		"tolerations": []object{{"operator": "Exists", "effect": "NoSchedule"}},
		"affinity": object{"nodeAffinity": object{"requiredDuringSchedulingIgnoredDuringExecution": object{
			"nodeSelectorTerms": []object{{"matchFields": []object{{"key": "metadata.name", "operator": "In", "values": []string{node}}}}}}}},
	})
	raw, err := json.Marshal(spec)
	if err != nil {
		return fmt.Errorf("localpath: encode pod %s: %w", name, err)
	}
	_, err = m.client.Create(ctx, podsPath(ns), kubernetes.Object{APIVersion: "v1", Kind: "Pod",
		Metadata: kubernetes.ObjectMeta{Name: name, Namespace: ns, Labels: map[string]string{"app.kubernetes.io/managed-by": "serendip", moveLabel: mv.Service}}, Spec: raw})
	if err != nil && !conflict(err) {
		return fmt.Errorf("localpath: start pod %s: %w", name, err)
	}
	return nil
}

func imagesOf(users []servicePod) []string {
	var out []string
	for _, u := range users {
		for _, c := range slices.Concat(u.spec.InitContainers, u.spec.Containers) {
			out = append(out, c.Image)
		}
	}
	slices.Sort(out)
	return slices.Compact(out)
}

// fetching are the reasons of a container whose image isn't there yet.
var fetching = []string{"", "ContainerCreating", "PodInitializing", "ErrImagePull", "ImagePullBackOff"}

// podsReady says what the move's pods still wait for, "" for nothing.
func (m *Mover) podsReady(ctx context.Context, ns string, mv reconcile.VolumeMove) (string, error) {
	pods, err := m.ownPods(ctx, ns, mv.Service)
	if err != nil {
		return "", err
	}
	up := map[string]bool{}
	for _, p := range pods {
		if p.Metadata.DeletionTimestamp != "" {
			return "an earlier copier is being removed", nil
		}
		var st struct {
			Phase      string `json:"phase"`
			Containers []struct {
				Image string `json:"image"`
				State struct {
					Running    *struct{} `json:"running"`
					Terminated *struct{} `json:"terminated"`
					Waiting    *struct {
						Reason string `json:"reason"`
					} `json:"waiting"`
				} `json:"state"`
			} `json:"containerStatuses"`
			Conditions []struct{ Type, Status, Message string } `json:"conditions"`
		}
		if err := unmarshal(p.Status, &st); err != nil {
			return "", fmt.Errorf("localpath: decode pod %s: %w", p.Metadata.Name, err)
		}
		for _, c := range st.Conditions {
			if c.Type == "PodScheduled" && c.Status == "False" {
				return "the cluster can't start the copier: " + c.Message, nil
			}
		}
		if p.Metadata.Name == movePod(mv.Service, podImages) {
			if len(st.Containers) == 0 {
				return "the service's images are fetched to " + mv.To, nil
			}
			for _, c := range st.Containers {
				if c.State.Terminated == nil && (c.State.Waiting == nil || slices.Contains(fetching, c.State.Waiting.Reason)) {
					return "the image " + c.Image + " is fetched to " + mv.To, nil
				}
			}
			continue
		}
		if st.Phase == "Failed" || st.Phase == "Succeeded" {
			return "", refuse("what copies the files ended by itself")
		}
		if len(st.Containers) != 1 || st.Containers[0].State.Running == nil {
			return "the copiers start", nil
		}
		up[p.Metadata.Name] = true
	}
	if !up[movePod(mv.Service, podFrom)] || !up[movePod(mv.Service, podTo)] {
		return "the copiers start", nil
	}
	return "", nil
}

func (m *Mover) ownPods(ctx context.Context, ns, service string) ([]kubernetes.Object, error) {
	pods, err := m.client.List(ctx, podsPath(ns)+"?labelSelector="+url.QueryEscape(moveLabel+"="+service))
	if err != nil {
		return nil, fmt.Errorf("localpath: list a move's pods: %w", err)
	}
	return pods, nil
}

func (m *Mover) run(ctx context.Context, ns, pod string, stdio kubernetes.ExecIO, script string, args ...string) error {
	return m.client.ExecStream(ctx, ns, pod, moveBox, append([]string{"sh", "-c", "set -eu; set -o pipefail; export LC_ALL=C; " + script, "sh"}, args...), stdio)
}

func (m *Mover) text(ctx context.Context, ns, pod, script string, args ...string) (string, error) {
	var out bytes.Buffer
	err := m.run(ctx, ns, pod, kubernetes.ExecIO{Stdout: &out}, script, args...)
	return strings.TrimSpace(out.String()), err
}

func (m *Mover) number(ctx context.Context, ns, pod, script string, args ...string) (int64, error) {
	s, err := m.text(ctx, ns, pod, script, args...)
	if err != nil {
		return 0, fmt.Errorf("localpath: ask %s: %w", pod, err)
	}
	n, err := strconv.ParseInt(s, 10, 64)
	if err != nil {
		return 0, fmt.Errorf("localpath: %s answered %q, not a number", pod, s)
	}
	return n, nil
}

// seeScript answers one checksum of everything under $1: each file's
// content, and every entry's kind, mode, owners and links, with a file's time
// (this tar doesn't keep a symbolic link's own, which nothing reads).
// Then how many files there are, and their bytes.
const seeScript = `cd "$1"
{ find . -type d -exec stat -c 'd %a %u %g %n' {} +
  find . -type f -exec stat -c 'f %a %u %g %h %Y %s %n' {} +
  find . ! -type d ! -type f -exec stat -c '%F %a %u %g %N' {} +
  find . -type f -print0 | xargs -0 -r sha256sum
} | sort | sha256sum | cut -d' ' -f1
find . -type f -print0 | tr -dc '\0' | wc -c
find . -type f -exec stat -c %s {} + | awk '{s += $1} END {printf "%.0f\n", s}'`

// CopyVolumes implements reconcile.VolumeMover. The files go through this
// process, over the API server's encrypted connections: no port is opened.
func (m *Mover) CopyVolumes(ctx context.Context, mv reconcile.VolumeMove) (files, size int64, err error) {
	ns, err := place(mv)
	if err != nil {
		return 0, 0, err
	}
	from, to := movePod(mv.Service, podFrom), movePod(mv.Service, podTo)
	for _, v := range mv.Volumes {
		dir := "/state/" + v.Name
		length, err := m.number(ctx, ns, from, `tar -C "$1" -cf - . | wc -c`, dir)
		if err != nil {
			return 0, 0, fmt.Errorf("localpath: measure %s: %w", v.Name, err)
		}
		r, w := io.Pipe()
		sent := make(chan error, 1)
		go func() {
			err := m.run(ctx, ns, from, kubernetes.ExecIO{Stdout: w}, `tar -C "$1" -cf - .`, dir)
			w.CloseWithError(err) // nil is the end
			sent <- err
		}()
		err = m.run(ctx, ns, to, kubernetes.ExecIO{Stdin: r, StdinBytes: length},
			`find "$1" -mindepth 1 -delete; head -c "$2" | tar -C "$1" -xpf -; sync`, dir, strconv.FormatInt(length, 10))
		r.CloseWithError(errors.New("the other side ended"))
		if serr := <-sent; err == nil {
			err = serr
		}
		if err != nil {
			return 0, 0, fmt.Errorf("localpath: copy %s: %w", v.Name, err)
		}
		type seen struct {
			s   string
			err error
		}
		there := make(chan seen, 1)
		go func() {
			s, err := m.text(ctx, ns, to, seeScript, dir)
			there <- seen{s, err}
		}()
		a, aerr := m.text(ctx, ns, from, seeScript, dir)
		b := <-there
		if err := errors.Join(aerr, b.err); err != nil {
			return 0, 0, fmt.Errorf("localpath: read %s back: %w", v.Name, err)
		}
		f := strings.Fields(a)
		if a != b.s || len(f) != 3 || len(f[0]) != 64 {
			return 0, 0, fmt.Errorf("localpath: %s isn't the same on both sides: %q and %q", v.Name, a, b.s)
		}
		n, nerr := strconv.ParseInt(f[1], 10, 64)
		sz, serr := strconv.ParseInt(f[2], 10, 64)
		if err := errors.Join(nerr, serr); err != nil {
			return 0, 0, fmt.Errorf("localpath: count %s: %w", v.Name, err)
		}
		files, size = files+n, size+sz
	}
	return files, size, nil
}

// journals are a move's, by claim. Without volumes in mv, all of the
// service's.
func (m *Mover) journals(ctx context.Context, mv reconcile.VolumeMove) (map[string]journaled, error) {
	pvs, err := m.client.List(ctx, pvsPath+"?labelSelector="+url.QueryEscape(moveLabel+"="+mv.Service))
	if err != nil {
		return nil, fmt.Errorf("localpath: list a move's volumes: %w", err)
	}
	out := map[string]journaled{}
	for _, pv := range pvs {
		note := pv.Metadata.Annotations[journalNote]
		if note == "" {
			continue
		}
		j := journaled{towards: pv.Metadata.Annotations[towardsNote], used: pv.Metadata.Annotations[usedNote] != ""}
		if err := json.Unmarshal([]byte(note), &j.journal); err != nil {
			return nil, fmt.Errorf("localpath: decode the move's record on volume %s: %w", pv.Metadata.Name, err)
		}
		out[j.Claim.Metadata.Name] = j
	}
	return out, nil
}

// Switched implements reconcile.VolumeMover.
func (m *Mover) Switched(ctx context.Context, mv reconcile.VolumeMove) (reconcile.SwitchState, error) {
	js, err := m.journals(ctx, mv)
	if err != nil {
		return "", err
	}
	if len(js) == 0 {
		return reconcile.SwitchedNone, nil
	}
	old, fresh := 0, 0
	for _, j := range js {
		c, ok, err := m.claim(ctx, j.Claim.Metadata.Namespace, j.Claim.Metadata.Name)
		switch {
		case err != nil:
			return "", err
		case ok && !c.going() && c.volume == j.Old:
			old++
		case ok && !c.going() && c.volume == j.New:
			fresh++
		}
	}
	switch {
	case old == len(js):
		return reconcile.SwitchedNone, nil
	case fresh == len(js):
		return reconcile.SwitchedAll, nil
	}
	return reconcile.SwitchedSome, nil
}

func (m *Mover) patchPV(ctx context.Context, name string, patch object) error {
	if _, err := m.client.Patch(ctx, pvsPath+"/"+name, patch); err != nil {
		return fmt.Errorf("localpath: change volume %s: %w", name, err)
	}
	return nil
}

// gonePods deletes a move's pods, and answers true once they're gone: a
// claim isn't deleted while a pod has it.
func (m *Mover) gonePods(ctx context.Context, ns, service string) (bool, error) {
	pods, err := m.ownPods(ctx, ns, service)
	if err != nil {
		return false, err
	}
	for _, p := range pods {
		if p.Metadata.DeletionTimestamp == "" {
			if err := m.client.Delete(ctx, podsPath(ns)+"/"+p.Metadata.Name); err != nil && !errors.Is(err, kubernetes.ErrNotFound) {
				return false, fmt.Errorf("localpath: delete pod %s: %w", p.Metadata.Name, err)
			}
		}
	}
	return len(pods) == 0, nil
}

// freeClaims deletes the finished pods that used the claims, such as the
// one that set the service up: the cluster deletes no claim that a pod has,
// finished or not. A running one is somebody else's, and is named.
func (m *Mover) freeClaims(ctx context.Context, ns string, claims []string) (bool, error) {
	pods, err := m.client.List(ctx, podsPath(ns))
	if err != nil {
		return false, fmt.Errorf("localpath: list pods: %w", err)
	}
	free := true
	for _, p := range pods {
		var spec podView
		var st struct {
			Phase string `json:"phase"`
		}
		if err := errors.Join(unmarshal(p.Spec, &spec), unmarshal(p.Status, &st)); err != nil {
			return false, fmt.Errorf("localpath: decode pod %s: %w", p.Metadata.Name, err)
		}
		if !slices.ContainsFunc(claims, spec.has) {
			continue
		}
		free = false
		if p.Metadata.DeletionTimestamp != "" {
			continue
		}
		if st.Phase != "Succeeded" && st.Phase != "Failed" {
			return false, fmt.Errorf("localpath: pod %s/%s uses a volume of the service, which should be stopped", ns, p.Metadata.Name)
		}
		if err := m.client.Delete(ctx, podsPath(ns)+"/"+p.Metadata.Name); err != nil && !errors.Is(err, kubernetes.ErrNotFound) {
			return false, fmt.Errorf("localpath: delete the finished pod %s: %w", p.Metadata.Name, err)
		}
	}
	return free, nil
}

func (s podView) has(claim string) bool {
	for _, v := range s.Volumes {
		if v.Claim != nil && v.Claim.Name == claim {
			return true
		}
	}
	return false
}

// Switch implements reconcile.VolumeMover.
func (m *Mover) Switch(ctx context.Context, mv reconcile.VolumeMove, back bool) (bool, error) {
	ns, err := place(mv)
	if err != nil {
		return false, err
	}
	if gone, err := m.gonePods(ctx, ns, mv.Service); err != nil || !gone {
		return false, err
	}
	js, err := m.journals(ctx, mv)
	if err != nil {
		return false, err
	}
	if back && len(js) == 0 {
		return true, nil // it was never begun
	}
	if !back {
		// Every volume has its record before the first claim is touched.
		for _, v := range mv.Volumes {
			if _, ok := js[v.Claim]; ok {
				continue
			}
			if err := m.record(ctx, mv, v); err != nil {
				return false, err
			}
			return false, nil // read again what the cluster has now
		}
	}
	return m.switchAll(ctx, mv.Service, js, back)
}

// record writes a volume's journal on its copy.
func (m *Mover) record(ctx context.Context, mv reconcile.VolumeMove, v reconcile.StateVolume) error {
	c, ok, err := m.claim(ctx, v.Partition, v.Claim)
	if err != nil {
		return err
	}
	s, sok, err := m.claim(ctx, v.Partition, stagedClaim(v.Claim))
	if err != nil {
		return err
	}
	if !ok || !sok || c.going() || s.going() || c.phase != "Bound" || s.phase != "Bound" {
		return fmt.Errorf("localpath: the claim %s/%s or its copy isn't bound", v.Partition, v.Claim)
	}
	old, err := m.pv(ctx, c.volume)
	if err != nil {
		return fmt.Errorf("localpath: read volume %s: %w", c.volume, err)
	}
	spec, err := withoutVolume(c.obj.Spec)
	if err != nil {
		return err
	}
	notes := maps.Clone(c.obj.Metadata.Annotations)
	// The cluster's own, about the volume it had.
	maps.DeleteFunc(notes, func(k, _ string) bool {
		return strings.HasPrefix(k, "pv.kubernetes.io/") || strings.HasPrefix(k, "volume.kubernetes.io/") || strings.HasPrefix(k, "volume.beta.kubernetes.io/")
	})
	j, err := json.Marshal(journal{Old: c.volume, New: s.volume, Policy: old.policy, Claim: kubernetes.Object{APIVersion: "v1", Kind: "PersistentVolumeClaim",
		Metadata: kubernetes.ObjectMeta{Name: v.Claim, Namespace: v.Partition, Labels: c.obj.Metadata.Labels, Annotations: notes, OwnerReferences: c.obj.Metadata.OwnerReferences}, Spec: spec}})
	if err != nil {
		return fmt.Errorf("localpath: encode the move's record: %w", err)
	}
	return m.patchPV(ctx, s.volume, object{
		"metadata": object{"labels": object{moveLabel: mv.Service}, "annotations": object{journalNote: string(j), towardsNote: towardsNew}},
		"spec":     object{"persistentVolumeReclaimPolicy": "Retain"}})
}

// switchAll takes one pass at giving every claim its volume: the new one, or
// with back the old one.
func (m *Mover) switchAll(ctx context.Context, service string, js map[string]journaled, back bool) (bool, error) {
	towards := towardsNew
	if back {
		towards = towardsOld
	}
	for _, name := range slices.Sorted(maps.Keys(js)) {
		if j := js[name]; j.towards != towards {
			if err := m.patchPV(ctx, j.New, object{"metadata": object{"annotations": object{towardsNote: towards}}}); err != nil {
				return false, err
			}
		}
	}
	// Every volume outlives its claim, the copies' own claims go, and the
	// volumes are reserved, before the first of the service's claims is
	// deleted.
	for _, name := range slices.Sorted(maps.Keys(js)) {
		for _, v := range []string{js[name].Old, js[name].New} {
			if err := m.retain(ctx, v); err != nil {
				return false, err
			}
		}
	}
	for _, name := range slices.Sorted(maps.Keys(js)) {
		j := js[name]
		ns := j.Claim.Metadata.Namespace
		if _, ok, err := m.claim(ctx, ns, stagedClaim(name)); err != nil {
			return false, err
		} else if ok {
			if err := m.client.Delete(ctx, claimsPath(ns)+"/"+stagedClaim(name)); err != nil && !errors.Is(err, kubernetes.ErrNotFound) {
				return false, fmt.Errorf("localpath: delete the copy's claim: %w", err)
			}
			return false, nil
		}
	}
	for _, name := range slices.Sorted(maps.Keys(js)) {
		j := js[name]
		want := j.New
		if back {
			want = j.Old
		}
		if err := m.reserve(ctx, j, want); err != nil {
			return false, err
		}
	}
	var still []string // the claims that change their volume
	ns := ""
	for _, name := range slices.Sorted(maps.Keys(js)) {
		j := js[name]
		other := j.Old
		if back {
			other = j.New
		}
		ns = j.Claim.Metadata.Namespace
		if c, ok, err := m.claim(ctx, ns, name); err != nil {
			return false, err
		} else if ok && (c.volume == other || c.going()) {
			still = append(still, name)
		}
	}
	if len(still) > 0 {
		if free, err := m.freeClaims(ctx, ns, still); err != nil || !free {
			return false, err
		}
	}
	done := true
	for _, name := range slices.Sorted(maps.Keys(js)) {
		j := js[name]
		want, other := j.New, j.Old
		if back {
			want, other = j.Old, j.New
		}
		ok, err := m.give(ctx, j, want, other)
		if err != nil {
			return false, err
		}
		done = done && ok
	}
	if !done || back {
		return done, nil
	}
	for _, j := range js {
		if !j.used {
			// Before the service starts on it.
			if err := m.patchPV(ctx, j.New, object{"metadata": object{"annotations": object{usedNote: "yes"}}}); err != nil {
				return false, err
			}
		}
	}
	return true, nil
}

func (m *Mover) retain(ctx context.Context, volume string) error {
	pv, err := m.pv(ctx, volume)
	if err != nil {
		return fmt.Errorf("localpath: read volume %s: %w", volume, err)
	}
	if pv.policy == "Retain" {
		return nil
	}
	return m.patchPV(ctx, volume, object{"spec": object{"persistentVolumeReclaimPolicy": "Retain"}})
}

// reserve keeps volume for j's claim by name, unless the claim has it. With
// a name and no UID, the cluster gives it to the claim of that name, and to
// no other.
func (m *Mover) reserve(ctx context.Context, j journaled, volume string) error {
	claim := j.Claim.Metadata
	pv, err := m.pv(ctx, volume)
	if err != nil {
		return fmt.Errorf("localpath: read volume %s: %w", volume, err)
	}
	c, ok, err := m.claim(ctx, claim.Namespace, claim.Name)
	if err != nil {
		return err
	}
	ours := pv.claim.Namespace == claim.Namespace && pv.claim.Name == claim.Name
	if ours && (pv.claim.UID == "" || (ok && pv.claim.UID == c.obj.Metadata.UID)) {
		return nil
	}
	return m.patchPV(ctx, volume, object{"spec": object{"claimRef": object{"apiVersion": "v1", "kind": "PersistentVolumeClaim",
		"namespace": claim.Namespace, "name": claim.Name, "uid": nil, "resourceVersion": nil}}})
}

// give takes one pass at j's claim having volume want instead of other.
func (m *Mover) give(ctx context.Context, j journaled, want, other string) (bool, error) {
	ns, name := j.Claim.Metadata.Namespace, j.Claim.Metadata.Name
	c, ok, err := m.claim(ctx, ns, name)
	switch {
	case err != nil:
		return false, err
	case ok && c.going():
		return false, nil // a pod still has it
	case ok && c.volume == want:
		return c.phase == "Bound", nil
	case ok && c.volume == "":
		return false, nil // the cluster gives it the reserved one
	case ok && c.volume != other:
		return false, fmt.Errorf("localpath: the claim %s/%s has volume %s, which is neither the old nor the new one", ns, name, c.volume)
	case ok:
		if err := m.client.Delete(ctx, claimsPath(ns)+"/"+name); err != nil && !errors.Is(err, kubernetes.ErrNotFound) {
			return false, fmt.Errorf("localpath: delete the claim %s/%s: %w", ns, name, err)
		}
		return false, nil
	}
	claim := j.Claim
	var spec map[string]json.RawMessage
	if err := json.Unmarshal(claim.Spec, &spec); err != nil {
		return false, fmt.Errorf("localpath: decode the move's record: %w", err)
	}
	spec["volumeName"], _ = json.Marshal(want)
	if claim.Spec, err = json.Marshal(spec); err != nil {
		return false, err
	}
	if _, err := m.client.Create(ctx, claimsPath(ns), claim); err != nil && !conflict(err) {
		return false, fmt.Errorf("localpath: make the claim %s/%s again: %w", ns, name, err)
	}
	return false, nil
}

// EndMove implements reconcile.VolumeMover.
func (m *Mover) EndMove(ctx context.Context, mv reconcile.VolumeMove) (bool, error) {
	ns, err := place(mv)
	if err != nil {
		return false, err
	}
	if gone, err := m.gonePods(ctx, ns, mv.Service); err != nil || !gone {
		return false, err
	}
	js, err := m.journals(ctx, mv)
	if err != nil {
		return false, err
	}
	at, err := m.Switched(ctx, mv)
	if err != nil {
		return false, err
	}
	if at == reconcile.SwitchedSome {
		return false, fmt.Errorf("localpath: %s has some of its volumes only; the switch has to be finished first", mv.Service)
	}
	done := true
	for _, j := range js {
		if at == reconcile.SwitchedAll {
			// The record goes last, so a pass that's cut short is taken again.
			if err := m.keep(ctx, mv.Service, j.Old, false); err != nil {
				return false, err
			}
			if err := m.settle(ctx, j.New, j.Policy); err != nil {
				return false, err
			}
			continue
		}
		if err := m.settle(ctx, j.Old, j.Policy); err != nil {
			return false, err
		}
		if j.used {
			if err := m.keep(ctx, mv.Service, j.New, true); err != nil {
				return false, err
			}
			if err := m.client.Delete(ctx, claimsPath(ns)+"/"+stagedClaim(j.Claim.Metadata.Name)); err != nil && !errors.Is(err, kubernetes.ErrNotFound) {
				return false, err
			}
			continue
		}
		gone, err := m.discard(ctx, j.New)
		if err != nil {
			return false, err
		}
		done = done && gone
	}
	if at == reconcile.SwitchedAll {
		return true, nil
	}
	// The copies no record was written for.
	for _, v := range mv.Volumes {
		c, ok, err := m.claim(ctx, v.Partition, stagedClaim(v.Claim))
		if err != nil {
			return false, err
		}
		if !ok {
			continue
		}
		done = false
		if !c.going() {
			if err := m.client.Delete(ctx, claimsPath(v.Partition)+"/"+stagedClaim(v.Claim)); err != nil && !errors.Is(err, kubernetes.ErrNotFound) {
				return false, fmt.Errorf("localpath: delete a copy's claim: %w", err)
			}
		}
	}
	return done, nil
}

// settle makes a volume the service has an ordinary one again.
func (m *Mover) settle(ctx context.Context, volume, policy string) error {
	return m.patchPV(ctx, volume, object{"metadata": object{"labels": object{moveLabel: nil, keptLabel: nil},
		"annotations": object{journalNote: nil, towardsNote: nil, usedNote: nil}}, "spec": object{"persistentVolumeReclaimPolicy": policy}})
}

// keep marks a volume the service doesn't have as kept.
func (m *Mover) keep(ctx context.Context, service, volume string, failed bool) error {
	var note any
	if failed {
		note = "yes"
	}
	return m.patchPV(ctx, volume, object{"metadata": object{"labels": object{moveLabel: nil, keptLabel: service},
		"annotations": object{copyNote: note, journalNote: nil, towardsNote: nil, usedNote: nil}}, "spec": object{"persistentVolumeReclaimPolicy": "Retain"}})
}

// discard has the cluster delete a volume with its files. A volume that no
// claim ever had isn't deleted by its policy, so one that's only reserved is
// first made one whose claim is gone.
func (m *Mover) discard(ctx context.Context, volume string) (bool, error) {
	pv, err := m.pv(ctx, volume)
	if errors.Is(err, kubernetes.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("localpath: read volume %s: %w", volume, err)
	}
	if c, ok, err := m.claim(ctx, pv.claim.Namespace, pv.claim.Name); err != nil {
		return false, err
	} else if ok && c.volume == volume {
		if c.obj.Metadata.Labels[moveLabel] == "" {
			return false, refuse("the volume %s is in use by %s/%s", volume, pv.claim.Namespace, pv.claim.Name)
		}
		if err := m.client.Delete(ctx, claimsPath(pv.claim.Namespace)+"/"+pv.claim.Name); err != nil && !errors.Is(err, kubernetes.ErrNotFound) {
			return false, fmt.Errorf("localpath: delete a copy's claim: %w", err)
		}
	}
	if pv.policy == "Delete" && pv.claim.UID != "" {
		return false, nil // the cluster is at it
	}
	spec := object{"persistentVolumeReclaimPolicy": "Delete"}
	if pv.claim.UID == "" {
		spec["claimRef"] = object{"uid": "00000000-0000-0000-0000-000000000000"}
	}
	return false, m.patchPV(ctx, volume, object{"spec": spec})
}

// KeptVolumes implements reconcile.VolumeMover.
func (m *Mover) KeptVolumes(ctx context.Context) ([]reconcile.KeptVolume, error) {
	pvs, err := m.client.List(ctx, pvsPath+"?labelSelector="+url.QueryEscape(keptLabel))
	if err != nil {
		return nil, fmt.Errorf("localpath: list the kept volumes: %w", err)
	}
	if len(pvs) == 0 {
		return nil, nil
	}
	names, err := m.machines(ctx)
	if err != nil {
		return nil, err
	}
	var out []reconcile.KeptVolume
	for _, obj := range pvs {
		pv, err := pvOf(obj)
		if err != nil {
			return nil, err
		}
		k := reconcile.KeptVolume{Service: obj.Metadata.Labels[keptLabel], Volume: obj.Metadata.Name, Copy: obj.Metadata.Annotations[copyNote] != ""}
		if len(pv.machines) == 1 {
			if k.Machine = names[pv.machines[0]]; k.Machine == "" {
				k.Machine = pv.machines[0]
			}
		}
		out = append(out, k)
	}
	return out, nil
}

// DeleteKept implements reconcile.VolumeMover.
func (m *Mover) DeleteKept(ctx context.Context, volume string) (bool, error) {
	pv, err := m.pv(ctx, volume)
	if errors.Is(err, kubernetes.ErrNotFound) {
		return true, nil
	}
	if err != nil {
		return false, fmt.Errorf("localpath: read volume %s: %w", volume, err)
	}
	if pv.obj.Metadata.Labels[keptLabel] == "" {
		return false, refuse("the volume %s isn't one that a move left", volume)
	}
	claims, err := m.client.List(ctx, "/api/v1/persistentvolumeclaims")
	if err != nil {
		return false, fmt.Errorf("localpath: list claims: %w", err)
	}
	for _, c := range claims {
		var spec appClaimSpec
		if err := unmarshal(c.Spec, &spec); err != nil {
			return false, fmt.Errorf("localpath: decode claim %s: %w", c.Metadata.Name, err)
		}
		if spec.VolumeName == volume {
			return false, refuse("the volume %s is in use by %s/%s", volume, c.Metadata.Namespace, c.Metadata.Name)
		}
	}
	return m.discard(ctx, volume)
}

// FinishSwitches ends every switch that a restart of Serendip cut short,
// before any service is set up: with some of its claims only, a service
// would start on half of its files, or as a new one. It changes nothing
// where no claim was touched yet. It gives up after finishLimit, for the
// caller to say so and try again.
func (m *Mover) FinishSwitches(ctx context.Context) error {
	ctx, cancel := context.WithTimeout(ctx, finishLimit)
	defer cancel()
	pvs, err := m.client.List(ctx, pvsPath+"?labelSelector="+url.QueryEscape(moveLabel))
	if err != nil {
		return fmt.Errorf("localpath: list the volumes being moved: %w", err)
	}
	services := map[string]bool{}
	for _, pv := range pvs {
		services[pv.Metadata.Labels[moveLabel]] = true
	}
	for _, service := range slices.Sorted(maps.Keys(services)) {
		mv := reconcile.VolumeMove{Service: service}
		at, err := m.Switched(ctx, mv)
		if err != nil {
			return err
		}
		if at != reconcile.SwitchedSome {
			continue
		}
		for {
			js, err := m.journals(ctx, mv)
			if err != nil {
				return err
			}
			back := slices.ContainsFunc(slices.Collect(maps.Values(js)), func(j journaled) bool { return j.towards == towardsOld })
			done, err := m.switchAll(ctx, service, js, back)
			if err != nil {
				return err
			}
			if done {
				break
			}
			select {
			case <-ctx.Done():
				return fmt.Errorf("localpath: finish giving %s its volumes: %w", service, ctx.Err())
			case <-time.After(250 * time.Millisecond):
			}
		}
	}
	return nil
}
