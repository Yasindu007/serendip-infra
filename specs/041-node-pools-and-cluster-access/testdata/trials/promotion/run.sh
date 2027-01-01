# run.sh NAME: applies the proposed plan; probes and a timeline until it ends.
. ./fn.sh; n=$1; rm -f $n.*
P=$(plans | awk '/Proposed/&&/ha:/{print $1; exit}'); echo $P > $n.id
IP=$($K -n shop get svc web -o jsonpath='{.spec.clusterIP}')
sudo cat /etc/rancher/k3s/k3s.yaml > kc; 
python3 - $n $IP $P <<'PY' &
import sys,time,subprocess,threading,urllib.request,json,os
n,ip,p=sys.argv[1:4]; key=subprocess.run(['sudo','cat','/var/lib/serendip/ops.key'],capture_output=True,text=True).stdout.strip()
end=[False]; rows={}
def probe(name,f,every):
    out=open(f'{n}.{name}','w')
    while not end[0]:
        t=time.time()
        try: f(); ok=1
        except Exception as e: ok=0
        out.write(f'{t:.1f} {ok} {time.time()-t:.2f}\n'); out.flush(); time.sleep(max(0,every-(time.time()-t)))
def web(): assert urllib.request.urlopen(f'http://{ip}/',timeout=2).read().strip()==b'ok'
def api(): subprocess.run(['k3s','kubectl','--kubeconfig','kc','--request-timeout=2s','get','--raw','/readyz'],check=True,capture_output=True,timeout=4)
def plan():
    r=urllib.request.Request(f'http://127.0.0.1:8088/v1/topologyplans/{p}',headers={'Authorization':'Bearer '+key}); return json.load(urllib.request.urlopen(r,timeout=5))
for a in (('web',web,.25),('api',api,1)): threading.Thread(target=probe,args=a,daemon=True).start()
log=open(f'{n}.log','w'); last=None
while True:
    try: d=plan()
    except Exception: time.sleep(1); continue
    s=d['status']; c=s.get('current',0); st=s.get('steps') or []
    cur=(s['phase'],c,d['spec']['steps'][c-1]['action'] if c else '',(st[c-1].get('message','') if c else '')[:260])
    if cur!=last: log.write(time.strftime('%T ',time.gmtime())+' '.join(map(str,cur))+'\n'); log.flush(); last=cur
    if s['phase'] in('Succeeded','Failed','Superseded'): break
    time.sleep(1)
time.sleep(5); end[0]=True; time.sleep(3); open(f'{n}.done','w').write(json.dumps(s,indent=1))
PY
sleep 2; ./s plan apply $P >/dev/null 2>apply.err || cat apply.err; 
