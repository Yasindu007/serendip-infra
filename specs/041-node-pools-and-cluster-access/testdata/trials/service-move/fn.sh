cd ~; K="sudo k3s kubectl"
jq_() { python3 -c "import json,sys; d=json.load(sys.stdin); $1"; }
id() { ./s node list --json | jq_ "
for n in d.get('items',d) if isinstance(d,dict) else d:
  if n['metadata']['name'].startswith('t009-$1'): print(n['metadata']['id'])" | head -1; }
nodes() { ./s node list --json | jq_ "
for n in d.get('items',d) if isinstance(d,dict) else d:
  s=n['status']; print(n['metadata']['name'].split('.')[0], s.get('phase'), n['spec'].get('role'), n['spec'].get('pool') or '-', 'cordoned' if n['spec'].get('schedulable') is False else 'open', s.get('emptiedBy','-')[:8], [c['message'][:160] for c in s.get('conditions',[]) if (c['type'] in('Joined','Removed') and c['status']=='False') or c['type']=='ControlPlanePlan'])"; }
plans() { ./s plan list --json | jq_ "
for p in d.get('items',d) if isinstance(d,dict) else d:
  s=p['status']; c=s.get('current',0); st=s.get('steps') or []
  print(p['metadata']['id'], p['metadata']['name'], s['phase'], 'step',c,'/',len(p['spec']['steps']), (p['spec']['steps'][c-1]['action']+': '+st[c-1].get('message','')[:220]) if c and st else '')"; }
