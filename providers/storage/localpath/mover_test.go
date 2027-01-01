package localpath_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"testing"

	"github.com/serendip-infra/serendip-infra/core/reconcile"
	"github.com/serendip-infra/serendip-infra/providers/storage/localpath"
)

// bindingCluster does to claims and volumes what a cluster does: it binds
// them, makes a new empty volume for a claim that no volume waits for, and
// deletes a volume with its files by its policy. Files are a word per volume.
type bindingCluster struct {
	t       *testing.T
	objects map[string]map[string]any
	files   map[string]string
	uid     int
	// dieAt makes every request fail from the nth write on, as when Serendip
	// is killed; 0 is never.
	dieAt, writes int
}

const (
	pvBase   = "/api/v1/persistentvolumes"
	idClaims = "/api/v1/namespaces/id/persistentvolumeclaims"
)

func merge(dst, patch map[string]any) {
	for k, v := range patch {
		if v == nil {
			delete(dst, k)
			continue
		}
		if pm, ok := v.(map[string]any); ok {
			dm, _ := dst[k].(map[string]any)
			if dm == nil {
				dm = map[string]any{}
				dst[k] = dm
			}
			merge(dm, pm)
			continue
		}
		dst[k] = v
	}
}

func at(o map[string]any, path ...string) string {
	for _, p := range path[:len(path)-1] {
		o, _ = o[p].(map[string]any)
	}
	s, _ := o[path[len(path)-1]].(string)
	return s
}

func (f *bindingCluster) newUID() string { f.uid++; return fmt.Sprintf("uid-%d", f.uid) }

func (f *bindingCluster) volume(name, machine, claim, uid, files string) {
	f.objects[pvBase+"/"+name] = map[string]any{
		"metadata": map[string]any{"name": name, "annotations": map[string]any{"pv.kubernetes.io/provisioned-by": "rancher.io/local-path"}},
		"spec": map[string]any{"persistentVolumeReclaimPolicy": "Delete",
			"claimRef": map[string]any{"namespace": "id", "name": claim, "uid": uid},
			"nodeAffinity": map[string]any{"required": map[string]any{"nodeSelectorTerms": []any{map[string]any{"matchExpressions": []any{
				map[string]any{"key": "kubernetes.io/hostname", "operator": "In", "values": []any{machine}}}}}}}},
		"status": map[string]any{"phase": "Bound"}}
	f.files[name] = files
}

func (f *bindingCluster) boundClaim(name, volume string, labels map[string]any) string {
	uid := f.newUID()
	f.objects[idClaims+"/"+name] = map[string]any{
		"metadata": map[string]any{"name": name, "namespace": "id", "uid": uid, "labels": labels,
			"annotations": map[string]any{"helm.sh/hook": "pre-install", "pv.kubernetes.io/bind-completed": "yes"}},
		"spec": map[string]any{"volumeName": volume, "storageClassName": "standard", "volumeMode": "Filesystem"}, "status": map[string]any{"phase": "Bound"}}
	return uid
}

// inUse: a pod has the claim, finished or not.
func (f *bindingCluster) inUse(claim string) bool {
	for p, o := range f.objects {
		if strings.Contains(p, "/pods/") {
			for _, v := range o["spec"].(map[string]any)["volumes"].([]any) {
				if at(v.(map[string]any), "persistentVolumeClaim", "claimName") == claim {
					return true
				}
			}
		}
	}
	return false
}

// settle is a round of the cluster's controllers.
func (f *bindingCluster) settle() {
	for _, path := range slices.Sorted(maps.Keys(f.objects)) {
		o := f.objects[path]
		if strings.HasPrefix(path, idClaims) && at(o, "metadata", "deletionTimestamp") != "" && !f.inUse(at(o, "metadata", "name")) {
			delete(f.objects, path)
			continue
		}
		if !strings.HasPrefix(path, idClaims) || at(o, "status", "phase") == "Bound" {
			continue
		}
		name, uid, want := at(o, "metadata", "name"), at(o, "metadata", "uid"), at(o, "spec", "volumeName")
		found := ""
		for vp, v := range f.objects {
			if strings.HasPrefix(vp, pvBase) && at(v, "spec", "claimRef", "name") == name && at(v, "spec", "claimRef", "uid") == "" && (want == "" || want == at(v, "metadata", "name")) {
				found = at(v, "metadata", "name")
			}
		}
		if found == "" && want != "" {
			continue // Pending, or lost
		}
		if found == "" {
			found = "empty-" + name
			f.volume(found, "m1", name, uid, "")
		}
		f.objects[pvBase+"/"+found]["spec"].(map[string]any)["claimRef"].(map[string]any)["uid"] = uid
		o["spec"].(map[string]any)["volumeName"] = found
		o["status"] = map[string]any{"phase": "Bound"}
	}
	for path, v := range f.objects {
		if !strings.HasPrefix(path, pvBase) {
			continue
		}
		c, ok := f.objects[idClaims+"/"+at(v, "spec", "claimRef", "name")]
		uid := at(v, "spec", "claimRef", "uid")
		if uid != "" && (!ok || at(c, "metadata", "uid") != uid) && at(v, "spec", "persistentVolumeReclaimPolicy") == "Delete" {
			delete(f.objects, path)
			delete(f.files, at(v, "metadata", "name"))
		}
	}
}

func (f *bindingCluster) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	path := r.URL.Path
	if r.Method != http.MethodGet {
		f.writes++
	}
	if f.dieAt > 0 && f.writes >= f.dieAt {
		w.WriteHeader(http.StatusForbidden)
		return
	}
	o, ok := f.objects[path]
	switch r.Method {
	case http.MethodPost:
		var in map[string]any
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			f.t.Error(err)
		}
		md := in["metadata"].(map[string]any)
		path += "/" + md["name"].(string)
		if _, ok := f.objects[path]; ok {
			w.WriteHeader(http.StatusConflict)
			return
		}
		md["uid"] = f.newUID()
		in["status"] = map[string]any{"phase": "Pending"}
		f.objects[path] = in
		f.settle()
		json.NewEncoder(w).Encode(in)
		return
	case http.MethodGet:
		if path == pvBase || path == "/api/v1/nodes" || path == "/api/v1/persistentvolumeclaims" || strings.HasSuffix(path, "/pods") {
			label, value, has := strings.Cut(r.URL.Query().Get("labelSelector"), "=")
			items := []any{}
			kind := path[strings.LastIndex(path, "/"):] + "/"
			for _, p := range slices.Sorted(maps.Keys(f.objects)) {
				labels, _ := f.objects[p]["metadata"].(map[string]any)["labels"].(map[string]any)
				got, there := labels[label]
				if strings.Contains(p, kind) && (label == "" || there && (!has || got == value)) {
					items = append(items, f.objects[p])
				}
			}
			json.NewEncoder(w).Encode(map[string]any{"items": items})
			return
		}
	}
	if !ok {
		w.WriteHeader(http.StatusNotFound)
		return
	}
	switch r.Method {
	case http.MethodPatch:
		var in map[string]any
		if err := json.NewDecoder(r.Body).Decode(&in); err != nil {
			f.t.Error(err)
		}
		merge(o, in)
	case http.MethodDelete:
		if strings.HasPrefix(path, idClaims) && f.inUse(at(o, "metadata", "name")) {
			o["metadata"].(map[string]any)["deletionTimestamp"] = "2027-01-01T00:00:00Z"
		} else {
			delete(f.objects, path)
		}
	}
	f.settle()
	json.NewEncoder(w).Encode(o)
}

var idMove = reconcile.VolumeMove{Service: "identity", From: "m1", To: "m2",
	Volumes: []reconcile.StateVolume{{Name: "db", Partition: "id", Claim: "db"}, {Name: "keys", Partition: "id", Claim: "keys"}}}

// copied is a cluster where the identity service's two volumes were copied.
func copied(t *testing.T) (*bindingCluster, *localpath.Mover) {
	t.Helper()
	f := &bindingCluster{t: t, objects: map[string]map[string]any{}, files: map[string]string{}}
	for _, m := range []string{"m1", "m2"} {
		f.objects["/api/v1/nodes/"+m] = map[string]any{"metadata": map[string]any{"name": m, "labels": map[string]any{"kubernetes.io/hostname": m}}}
	}
	for _, c := range []string{"db", "keys"} {
		f.volume("old-"+c, "m1", c, f.boundClaim(c, "old-"+c, map[string]any{"app": "sign-in"}), c)
		staged := "serendip-move-" + c
		f.volume("new-"+c, "m2", staged, f.boundClaim(staged, "new-"+c, map[string]any{"serendip.dev/move": "identity"}), c)
	}
	return f, localpath.NewMover(setupHandler(t, f.ServeHTTP))
}

func finish(t *testing.T, what string, step func() (bool, error)) {
	t.Helper()
	for range 60 {
		done, err := step()
		if err != nil {
			t.Fatalf("%s: %v", what, err)
		}
		if done {
			return
		}
	}
	t.Fatalf("%s: not done after 60 passes", what)
}

// holds checks that both claims have the volumes with that prefix, whole.
func (f *bindingCluster) holds(t *testing.T, prefix string) {
	t.Helper()
	for _, c := range []string{"db", "keys"} {
		o := f.objects[idClaims+"/"+c]
		if v := at(o, "spec", "volumeName"); v != prefix+c || f.files[v] != c || at(o, "status", "phase") != "Bound" {
			t.Errorf("claim %s has volume %q with files %q", c, v, f.files[v])
		}
		if at(o, "metadata", "labels", "app") != "sign-in" || at(o, "metadata", "annotations", "helm.sh/hook") != "pre-install" {
			t.Errorf("claim %s lost its labels or annotations: %v", c, o["metadata"])
		}
	}
	for v := range f.files {
		if strings.HasPrefix(v, "empty-") {
			t.Errorf("an empty volume was made: %s", v)
		}
	}
}

func TestMover_SwitchKeepsTheOldVolumesUntilTheyreDeleted(t *testing.T) {
	ctx := context.Background()
	f, m := copied(t)
	if _, err := m.DeleteKept(ctx, "old-db"); !errors.Is(err, reconcile.ErrMoveRefused) {
		t.Fatalf("deleting a volume in use: %v, want it refused", err)
	}
	finish(t, "switch", func() (bool, error) { return m.Switch(ctx, idMove, false) })
	f.holds(t, "new-")
	finish(t, "end", func() (bool, error) { return m.EndMove(ctx, idMove) })
	f.holds(t, "new-")
	if got := at(f.objects[pvBase+"/new-db"], "spec", "persistentVolumeReclaimPolicy"); got != "Delete" {
		t.Errorf("the new volume's policy is %s, want what the old one had", got)
	}
	kept, err := m.KeptVolumes(ctx)
	want := []reconcile.KeptVolume{{Service: "identity", Volume: "old-db", Machine: "m1"}, {Service: "identity", Volume: "old-keys", Machine: "m1"}}
	if err != nil || !slices.Equal(kept, want) {
		t.Fatalf("kept %v (%v), want %v", kept, err, want)
	}
	if _, err := m.DeleteKept(ctx, "new-db"); !errors.Is(err, reconcile.ErrMoveRefused) {
		t.Fatalf("deleting the new volume: %v, want it refused", err)
	}
	finish(t, "delete", func() (bool, error) { return m.DeleteKept(ctx, "old-db") })
	f.holds(t, "new-")
	if f.files["old-keys"] != "keys" || f.files["old-db"] != "" {
		t.Errorf("files left: %v, want only old-db gone", f.files)
	}
}

func TestMover_BackGivesTheOldVolumesAndKeepsAUsedCopy(t *testing.T) {
	ctx := context.Background()
	f, m := copied(t)
	finish(t, "switch", func() (bool, error) { return m.Switch(ctx, idMove, false) })
	finish(t, "back", func() (bool, error) { return m.Switch(ctx, idMove, true) })
	finish(t, "end", func() (bool, error) { return m.EndMove(ctx, idMove) })
	f.holds(t, "old-")
	if got := at(f.objects[pvBase+"/old-db"], "spec", "persistentVolumeReclaimPolicy"); got != "Delete" {
		t.Errorf("the old volume's policy is %s, want its own back", got)
	}
	kept, err := m.KeptVolumes(ctx)
	if err != nil || len(kept) != 2 || !kept[0].Copy || f.files["new-db"] != "db" {
		t.Errorf("kept %+v (%v), files %v: a copy the service may have used has to stay, and to be told apart", kept, err, f.files)
	}
}

func TestMover_ACopyNeverUsedIsDeleted(t *testing.T) {
	ctx := context.Background()
	f, m := copied(t)
	finish(t, "end", func() (bool, error) { return m.EndMove(ctx, idMove) })
	f.holds(t, "old-")
	if len(f.files) != 2 {
		t.Errorf("volumes left: %v, want the old two", f.files)
	}
}

// Serendip is killed at each write of a switch, and what sets the service up
// makes its missing claims before anything else. Whatever the moment, the
// service ends with one whole set of its files, never an empty volume.
func TestMover_KilledAtEveryWrite(t *testing.T) {
	ctx := context.Background()
	for _, back := range []bool{false, true} {
		for die := 1; ; die++ {
			f, m := copied(t)
			if back {
				finish(t, "switch", func() (bool, error) { return m.Switch(ctx, idMove, false) })
			}
			f.writes, f.dieAt = 0, die
			var err error
			done := false
			for i := 0; i < 60 && err == nil && !done; i++ {
				done, err = m.Switch(ctx, idMove, back)
			}
			if done {
				if die < 8 {
					t.Fatalf("back %v: a switch took only %d writes", back, die)
				}
				break
			}
			f.dieAt = 0
			// The set-up's claims, without a volume's name.
			for _, c := range []string{"db", "keys"} {
				if _, ok := f.objects[idClaims+"/"+c]; !ok {
					f.objects[idClaims+"/"+c] = map[string]any{"metadata": map[string]any{"name": c, "namespace": "id", "uid": f.newUID(),
						"labels": map[string]any{"app": "sign-in"}, "annotations": map[string]any{"helm.sh/hook": "pre-install"}},
						"spec": map[string]any{"storageClassName": "standard"}, "status": map[string]any{"phase": "Pending"}}
				}
			}
			f.settle()
			if err := m.FinishSwitches(ctx); err != nil {
				t.Fatalf("back %v, killed at write %d: %v", back, die, err)
			}
			state, err := m.Switched(ctx, idMove)
			if err != nil || state == reconcile.SwitchedSome {
				t.Fatalf("back %v, killed at write %d: switched %s (%v)", back, die, state, err)
			}
			finish(t, "end", func() (bool, error) { return m.EndMove(ctx, idMove) })
			prefix := "old-"
			if state == reconcile.SwitchedAll {
				prefix = "new-"
			}
			f.holds(t, prefix)
			if t.Failed() {
				t.Fatalf("back %v, killed at write %d", back, die)
			}
		}
	}
}

// The cluster deletes no claim that a pod has, a finished one included: a
// service's own set-up pod would hold the switch up for good.
func TestMover_AFinishedPodDoesntHoldTheSwitchUp(t *testing.T) {
	ctx := context.Background()
	for _, phase := range []string{"Succeeded", "Running"} {
		f, m := copied(t)
		f.objects["/api/v1/namespaces/id/pods/other"] = map[string]any{"metadata": map[string]any{"name": "other", "namespace": "id"},
			"spec":   map[string]any{"volumes": []any{map[string]any{"name": "v", "persistentVolumeClaim": map[string]any{"claimName": "db"}}}},
			"status": map[string]any{"phase": phase}}
		if phase == "Succeeded" {
			finish(t, "switch", func() (bool, error) { return m.Switch(ctx, idMove, false) })
			f.holds(t, "new-")
			continue
		}
		var err error
		for i := 0; i < 20 && err == nil; i++ {
			_, err = m.Switch(ctx, idMove, false)
		}
		if err == nil || !strings.Contains(err.Error(), "id/other") {
			t.Errorf("err %v, want the running pod named", err)
		}
		f.holds(t, "old-")
	}
}

func TestMover_PlaceIsTheMachineOfAll(t *testing.T) {
	ctx := context.Background()
	f, m := copied(t)
	if got, err := m.Place(ctx, idMove.Volumes); err != nil || got != (reconcile.VolumePlace{Found: true, Local: true, Machine: "m1"}) {
		t.Fatalf("place %+v (%v)", got, err)
	}
	delete(f.objects, idClaims+"/db")
	if got, err := m.Place(ctx, idMove.Volumes); err != nil || got.Found {
		t.Fatalf("with a claim missing: %+v (%v), want not found", got, err)
	}
}

func TestMover_RefusesAMachineWithoutRoom(t *testing.T) {
	f, _ := copied(t)
	for _, c := range []string{"db", "keys"} {
		delete(f.objects, idClaims+"/serendip-move-"+c)
	}
	m := localpath.NewMover(setupHandler(t, f.ServeHTTP))
	f.objects["/api/v1/nodes/m2"]["status"] = map[string]any{"allocatable": map[string]any{"memory": "1Gi", "cpu": "2"},
		"conditions": []any{map[string]any{"type": "Ready", "status": "True"}}}
	pod := func(name, node, mem string, priority int, claim string) {
		f.objects["/api/v1/namespaces/id/pods/"+name] = map[string]any{"metadata": map[string]any{"name": name, "namespace": "id"},
			"spec": map[string]any{"nodeName": node, "priority": priority,
				"containers": []any{map[string]any{"name": "c", "image": "i", "resources": map[string]any{"requests": map[string]any{"memory": mem}}}},
				"volumes":    []any{map[string]any{"name": "v", "persistentVolumeClaim": map[string]any{"claimName": claim}}}},
			"status": map[string]any{"phase": "Running"}}
	}
	pod("sign-in", "m1", "600Mi", 1000, "db")
	// This one gives way to the platform; the fake lists it for m2 as well.
	pod("an-app", "m2", "900Mi", 0, "other")
	if _, err := m.PrepareMove(context.Background(), idMove); err == nil || !errors.Is(err, reconcile.ErrMoveRefused) {
		// sign-in itself is counted on m2 by the fake: 600 + 600 > 1024.
		t.Fatalf("err %v, want it refused for its memory", err)
	} else if !strings.Contains(err.Error(), "memory") {
		t.Errorf("%v doesn't say memory", err)
	}
	if f.writes != 0 {
		t.Errorf("%d writes before the refusal", f.writes)
	}
}
