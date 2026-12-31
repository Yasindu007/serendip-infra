U=https://dev-whoami-test.stage.serendipinfra.com/; K="sudo k3s kubectl"
P=$($K get pods -n kgateway-system -o wide --no-headers | awk "/^serendip-external/{print \$6}")
S=$($K get svc -n kgateway-system serendip-external -o jsonpath="{.spec.clusterIP}")
echo "pod $P service $S"
for w in machine=10.77.0.10 service=$S pod=$P; do n=${w%%=*}; DIAL=${w#*=}:443 /tmp/steady call $U 950s 2>&1 | grep -E "requests|began|^  [0-9]" | cut -c1-150 > ~/way-$n.txt & done
($K get events -A -w --output-watch-events=false --no-headers 2>/dev/null | while read l; do echo "$(date -u +%T.%N | cut -c1-10) $l"; done > ~/events.txt) & E=$!
for n in $(seq 11); do echo "== return $n $(date -u +%T)"; bash ~/return.sh cordon 50; done
wait %1 %2 %3; kill $E; echo ALL-DONE
