cd ~; . ./fn.sh
prop() { for i in $(seq 40); do plans | grep -q "movePlatformServices Proposed" && return; sleep 3; done; echo no-proposal; }
prop; echo "== identity switching +1.6"; bash killat.sh identity Switching 1.6; touch stop; sleep 4; python3 live.py sum kill-identity-Switching; python3 live.py state k1 >/dev/null; python3 cmp.py before k1 | cut -c1-70
prop; echo "== logs copying +6"; bash killat.sh logs Copying 6; touch stop; sleep 4; python3 live.py sum kill-logs-Copying; python3 live.py state k2 >/dev/null; python3 cmp.py before k2 | cut -c1-70
prop; echo "== metrics starting +0.3"; bash killat.sh metrics Starting 0.3; touch stop; sleep 4; python3 live.py sum kill-metrics-Starting; python3 live.py state k3 >/dev/null; python3 cmp.py before k3 | cut -c1-70; echo ALLDONE
