# killat.sh SERVICE PHASE: applies the move and kills serendipd once that service is in that phase
cd ~; . ./fn.sh; rm -f stop; P=$(plans | awk '$2=="movePlatformServices"&&/Proposed/{print $1; exit}'); [ -n "$P" ] || { echo none; plans | tail -2; exit 1; }
nohup python3 live.py probe 400 kill-$1-$2 >/dev/null 2>&1 &
./s plan apply $P >/dev/null 2>&1; echo $P > kill.id
python3 - $P $1 $2 ${3:-0} <<'PY'
import json,subprocess,sys,time,urllib.request
p,svc,ph,wait=sys.argv[1:]; key=subprocess.run(["sudo","cat","/var/lib/serendip/ops.key"],capture_output=True,text=True).stdout.strip()
end=time.time()+420; done=False
while time.time()<end:
    try: s=json.load(urllib.request.urlopen(urllib.request.Request("http://127.0.0.1:8088/v1/topologyplans/"+p,headers={"Authorization":"Bearer "+key}),timeout=3))["status"]
    except Exception: time.sleep(.3); continue
    if not done and any(m["service"]==svc and m["phase"]==ph for m in s.get("moves",[])):
        time.sleep(float(wait)); subprocess.run(["sudo","systemctl","kill","-s","KILL","serendipd"]); done=True; print(time.strftime("%T",time.gmtime()),"killed at",svc,ph); print(subprocess.run("sudo k3s kubectl get pvc -A --no-headers | grep -v ' Bound'",shell=True,capture_output=True,text=True).stdout[:400])
    if s["phase"] in("Succeeded","Failed"): break
    time.sleep(.15)
st=s.get("steps") or []; c=s.get("current",0); print(time.strftime("%T",time.gmtime()),s["phase"],c,(st[c-1].get("message","") if c else "")[:400]); print([(m["service"],m["phase"]) for m in s.get("moves",[])])
PY
