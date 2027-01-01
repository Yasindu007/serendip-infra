cd ~; . ./fn.sh
prop() { for i in $(seq 40); do plans | grep -q "$1 Proposed" && return; sleep 3; done; echo no-proposal $1; }
prop movePlatformServices; echo "== metrics starting +0.3"; bash killat.sh metrics Starting 0.3; touch stop; sleep 4; python3 live.py sum kill-metrics-Starting
prop movePlatformServices; rm -f stop; P=$(plans | awk '$2=="movePlatformServices"&&/Proposed/{print $1; exit}'); [ -n "$P" ] && { echo "== rest"; ./s plan apply $P >/dev/null 2>&1; for i in $(seq 200); do l=$(plans 2>/dev/null | grep $P); echo "$l" | grep -q "Succeeded\|Failed" && break; sleep 2; done; echo "$l" | cut -c1-300; }
prop deleteOldVolumes; echo "== delete"; P=$(plans | awk '$2=="deleteOldVolumes"&&/Proposed/{print $1; exit}'); ./s plan apply $P >/dev/null 2>&1; for i in $(seq 100); do l=$(plans 2>/dev/null | grep $P); echo "$l" | grep -q "Succeeded\|Failed" && break; sleep 2; done; echo "$l" | cut -c1-300
echo "== swap"; ./s node move-pool $(id 2) --pool pool-platform 2>&1 | grep -m1 '"name"\|refused'; sleep 2; ./s node move-pool $(id 3) --pool pool-apps 2>&1 | grep -m1 '"name"\|refused'; sleep 15
echo "== claim 2"; bash killclaim.sh 2 claim2
