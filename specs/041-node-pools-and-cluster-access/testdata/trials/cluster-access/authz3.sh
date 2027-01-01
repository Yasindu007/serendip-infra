cd ~; . ./fn.sh; N=t010-own; U="--as=t010-owner --as-group=t010-owners --as-group=system:authenticated"
can() { echo "  $1 $2/$3: $($K auth can-i $1 $2 --subresource=$3 $U 2>/dev/null)"; }
echo "narrow list:"; can get nodes proxy; can get pods exec; can create pods exec; can create serviceaccounts token
$K create clusterrole t010-r --verb=get,list,watch --resource='nodes/proxy' >/dev/null; $K create clusterrolebinding t010-r --clusterrole=t010-r --serviceaccount=$N:bot2 >/dev/null; $K -n $N create sa bot2 >/dev/null
T=$($K -n $N create token bot2); W=$($K -n $N get pod priv -o jsonpath='{.spec.nodeName}')
echo "a GET on nodes/proxy only, asking the kubelet to run a command in a pod:"
timeout 5 curl -sk -o /dev/null -w "  answer %{http_code}\n" --http1.1 -H "Authorization: Bearer $T" -H "Connection: Upgrade" -H "Upgrade: websocket" -H "Sec-WebSocket-Version: 13" -H "Sec-WebSocket-Key: dGVzdHRlc3R0ZXN0dGVzdA==" -H "Sec-WebSocket-Protocol: v4.channel.k8s.io" "https://127.0.0.1:6443/api/v1/nodes/$W/proxy/exec/$N/priv/c?command=touch&command=/tmp/t010-ran&output=1"
sleep 1; echo "  did it run? $($K -n $N exec priv -- ls /tmp/t010-ran 2>&1 | head -1)"
$K delete clusterrole/t010-r clusterrolebinding/t010-r >/dev/null; bash authz.sh clean 2>&1 | tail -2
