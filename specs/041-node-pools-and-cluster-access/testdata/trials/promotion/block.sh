# Once the worker's service is gone, the way to the primary's API is refused.
while systemctl cat k3s-agent >/dev/null 2>&1; do sleep 0.3; done
sudo iptables -I OUTPUT -p tcp -d 10.88.0.11 --dport 6443 -j REJECT --reject-with tcp-reset; date -u +%T > blocked
