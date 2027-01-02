package catalog

// Spec 041 T007: node pools, copies and recovery are fields of the resource
// document. The CLI sets them with flags; an MCP tool writes them in the
// document itself, so the flags are CLI-only, like --secret-env.

const (
	poolCLIOnly     = "an assistant writes spec.pool in the resource document"
	recoveryCLIOnly = "an assistant writes spec.recovery in the resource document"
	replicasCLIOnly = "an assistant writes spec.overrides.config.replicas in the resource document"
	borrowsCLIOnly  = "only a person changes a pool"
)

var (
	poolParam = Param{Name: "pool", In: InEdit, CLIOnly: poolCLIOnly,
		Description: `The NodePool its apps run in, by ID; "" for the default`}
	recoveryParam = Param{Name: "recovery", In: InEdit, Enum: []string{"fast", "default"}, CLIOnly: recoveryCLIOnly,
		Description: "How soon a new copy starts when its machine is gone: fast is 60 seconds, default is 5 minutes. With fast, the app runs twice for as long as its machine is only cut off, so timed jobs, queues and writes to other systems can be done twice"}
	replicasParam = Param{Name: "replicas", In: InEdit, Type: Integer, CLIOnly: replicasCLIOnly,
		Description: "How many copies it runs in its Environment. 1 keeps an app that can't run beside itself at one copy, in production too"}
	borrowsParam = Param{Name: "borrows", In: InEdit, Type: Boolean, CLIOnly: borrowsCLIOnly,
		Description: "Whether its apps run on the platform pool's machines while none of its own is on (true), or wait (false)"}
	// copiesParam is a promote's, and a template's, answer to how many.
	copiesParam = Param{Name: "replicas", In: InField, Type: Integer}
)

func copiesField(description string) Param {
	p := copiesParam
	p.Description = description
	return p
}

// placementParams are the flags each kind's create and update take.
var placementParams = map[string][]Param{
	"Component":   {poolParam, recoveryParam},
	"Environment": {poolParam},
	"Deployment":  {replicasParam},
	"NodePool":    {borrowsParam},
}

// withPlacement applies those flags after edit, which may be nil.
func withPlacement(edit func(map[string]any, map[string]any) (map[string]any, error)) func(map[string]any, map[string]any) (map[string]any, error) {
	return func(doc map[string]any, args map[string]any) (map[string]any, error) {
		var err error
		if edit != nil {
			if doc, err = edit(doc, args); err != nil {
				return nil, err
			}
		}
		set := func(name string, v any, path ...string) {
			if err != nil {
				return
			}
			var at map[string]any
			if at, err = objectAt(doc, path, true); err != nil {
				return
			}
			if v == "" {
				delete(at, name)
			} else {
				at[name] = v
			}
		}
		if v, ok := args["pool"].(string); ok {
			set("pool", v, "spec")
		}
		if v, ok := args["recovery"].(string); ok {
			if v == "default" {
				v = ""
			}
			set("recovery", v, "spec")
		}
		if v, ok := args["borrows"].(bool); ok {
			set("borrows", v, "spec")
		}
		if v := args["replicas"]; v != nil {
			set("replicas", v, "spec", "overrides", "config")
		}
		if err != nil {
			return nil, err
		}
		return doc, nil
	}
}

// placementNotes end the summaries of the generic operations these fields
// are written with: what each does, and what it risks.
var placementNotes = func() map[string]string {
	const (
		component = `. spec.pool is the NodePool it runs in, by ID (its Environment's, or the apps pool, when left out). ` +
			`spec.recovery "fast" starts a new copy 60 seconds after its machine is gone instead of 5 minutes. A machine that's only cut off goes on running the old copy, so the app then runs twice, for as long as that lasts, and can do timed jobs, queued work and writes to other systems twice. ` +
			`It's never on by itself. An assistant can't set it: it asks with approvals_request (verb fastRecovery, kind Component), and a person who is the app's Owner decides. Turning it off needs no one. Refused with a volume`
		deployment  = `. spec.overrides.config.replicas is how many copies run. Left out of a new one, it's 1, or 2 in a production Environment with two machines on, for an app without a volume that is open to the outside or names a health path (environments copies says which, and why). Set 1 for an app that can't run beside itself`
		environment = `. spec.pool is the NodePool its apps run in, by ID, unless a Component names another; the apps pool when left out`
		pool        = `. A new pool is for apps: {"metadata": {"name": "gpu"}, "spec": {"borrows": false}}. spec.borrows true lets its apps run on the platform pool's machines while none of its own is on; otherwise they wait. Machines go in with node move-pool. Only an Owner at /, and a person`
	)
	return map[string]string{
		"components_create": component, "components_update": component,
		"deployments_create": deployment, "deployments_update": deployment,
		"environments_create": environment, "environments_update": environment,
		"nodepools_create": pool, "nodepools_update": pool,
		"nodepools_list":   ": what each is for, its machines and those on, what runs outside it or waits",
		"nodepools_delete": ". Refused for a built-in one, and while a machine, an app or an Environment names it",
	}
}()
