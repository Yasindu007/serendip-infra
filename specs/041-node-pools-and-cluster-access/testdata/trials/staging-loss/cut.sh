# cut.sh SECONDS, as root on the machine: its network goes off for that long. Writes each second which test copies run there.
I=$(ip -o route get 10.77.0.10 | grep -o 'dev [^ ]*' | cut -d' ' -f2); O=/var/tmp/t006-cut.txt; : > $O
shutdown -r +$(( $1 / 60 + 6 )) >/dev/null 2>&1   # if it doesn't come back by itself
( was=x; e=$((SECONDS+$1+240)); while [ $SECONDS -lt $e ]; do w=$(k3s crictl ps -o json 2>/dev/null | python3 -c 'import json,sys
print(" ".join(sorted(c["labels"]["io.kubernetes.pod.name"] for c in json.load(sys.stdin)["containers"] if c["image"].get("userSpecifiedImage","").find("steady")>=0 or c["labels"]["io.kubernetes.pod.name"].startswith(("fast-","slow-","two-")))))'); [ "$w" = "$was" ] || { date -u +"%T runs: $w" >> $O; was=$w; }; sleep 1; done; echo END >> $O ) &
sleep 10; date -u +"%T network off" >> $O; ip link set "$I" down; sleep "$1"; ip link set "$I" up; networkctl reconfigure "$I" 2>/dev/null || systemctl restart systemd-networkd; date -u +"%T network on" >> $O
for i in $(seq 60); do ping -c1 -W1 10.77.0.10 >/dev/null 2>&1 && { date -u +"%T reaches stage-1" >> $O; shutdown -c; break; }; sleep 1; done; wait
