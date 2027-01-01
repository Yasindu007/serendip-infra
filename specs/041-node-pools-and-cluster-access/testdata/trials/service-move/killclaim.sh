# kills serendipd at the Nth deletion of one of sign-in's claims, when only some have their new volumes
cd ~; . ./fn.sh; rm -f stop
for i in $(seq 40); do P=$(plans | awk '$2=="movePlatformServices"&&/Proposed/{print $1; exit}'); [ -n "$P" ] && break; sleep 3; done; [ -n "$P" ] || { echo none; exit 1; }
nohup python3 live.py probe 400 $2 >/dev/null 2>&1 &
( $K -n serendip-identity get pvc --watch-only --output-watch-events --no-headers | awk -v n=$1 '/DELETED/&&/thunderid/&&!/serendip-move/{c++; if(c==n){print "x"; fflush(); exit}}' | { read x; sudo systemctl kill -s KILL serendipd; echo "$(date -u +%T) killed"; $K -n serendip-identity get pvc --no-headers | awk '{print $1,$2,$3}'; } ) &
./s plan apply $P >/dev/null 2>&1; echo $P > kill.id
for i in $(seq 200); do l=$(plans 2>/dev/null | grep $P); echo "$l" | grep -q "Succeeded\|Failed" && break; sleep 2; done; date -u +%T; echo "$l" | cut -c1-500
./s plan get $P --json | jq_ "print([(m['service'],m['phase']) for m in d['status'].get('moves')]); print([s.get('message') for s in d['status']['steps'] if 'Sign-in' in s.get('message','')])"
touch stop; sleep 4; python3 live.py sum $2; python3 live.py state $2 >/dev/null; python3 cmp.py before $2 | cut -c1-70; $K get pv --no-headers | awk '{print $5,$4,$6}' | sort | uniq -c; echo ALLDONE
