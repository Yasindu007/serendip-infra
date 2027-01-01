IP=$(sudo k3s kubectl --request-timeout=3s -n shop get svc web 2>&1 | tail -1 | cut -c1-120); echo "api: $IP"
date -u +%T; sudo systemctl stop k3s
sudo k3s server --cluster-reset 2>&1 | grep -v "^I0\|^W0\|^E0" | tail -3 | cut -c1-400
date -u +%T; sudo systemctl start k3s; sudo k3s kubectl get nodes --no-headers | cut -c1-90; sudo k3s kubectl -n shop get cm after-loss -o jsonpath='{.data}'; echo; date -u +%T
. ./fn.sh; $K -n shop get pods --no-headers; tail -2 c.api
