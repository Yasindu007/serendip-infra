# watch.sh SECONDS: on stage-1, calls the three apps 20 times a second each, and writes every change of their copies, with what Serendip says.
. ~/.profile; K="sudo k3s kubectl"; J() { python3 -c "import json;print(json.load(open('/home/ubuntu/t006.json'))$1)"; }
NS=$($K get deploy -A --no-headers | awk '$2 ~ /^(fast|slow|two)-/{print $1}' | sort -u)
for a in fast slow two; do /tmp/steady call $(J "['$a']['url']") ${1}s > ~/t006-$a.txt 2>&1 & done
was=""; says=""; e=$((SECONDS+$1)); while [ $SECONDS -lt $e ]; do
 w="off=$($K get nodes --no-headers | awk '$2 !~ /^Ready/{printf "%s ", substr($1,1,7)}') $(for n in $NS; do $K get pods -n $n --no-headers -o wide; done | awk '{print substr($1,1,4) ".." substr($1,length($1)-4),$2,$3,substr($(NF-2),1,7)}' | sort | tr '\n' ';')"
 [ "$w" = "$was" ] || { date -u +"%T $w"; was=$w; }
 if [ $((SECONDS % 5)) = 0 ]; then s=$(serendip failures --json 2>/dev/null | python3 -c 'import json,sys
ids={v["id"]:k for k,v in json.load(open("/home/ubuntu/t006.json")).items() if isinstance(v,dict)}
for a in json.load(sys.stdin):
    if a["deployment"] in ids: print("   says", ids[a["deployment"]], "down" if a["now"]["down"] else "up", a["now"].get("backBy","")[11:19], a["now"]["text"].replace(".asia-southeast1-b.c.serendip-test-517008.internal",""))'); [ "$s" = "$says" ] || { date -u +"%T"; echo "$s"; says=$s; }; fi
 sleep 1; done; wait; for a in fast slow two; do echo "== $a"; cut -c1-230 ~/t006-$a.txt | head -5; done; echo ALL-DONE
