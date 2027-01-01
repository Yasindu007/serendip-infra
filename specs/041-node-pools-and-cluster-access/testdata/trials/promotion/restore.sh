B=$(sudo sh -c 'ls -d /var/lib/serendip-agent/backups/* | tail -1'); F=$(sudo sh -c "ls $B/serendip-t*"); echo "$F"
sudo sh -c "cd $B && sha256sum serendip-t*" ; sudo grep sha256 $B/serendip-backup.json
date -u +%T; sudo systemctl stop k3s
sudo k3s server --cluster-reset --cluster-reset-restore-path=$F 2>&1 | grep -i "level=\(info\|fatal\|error\)" | tail -3 | cut -c1-300
date -u +%T; sudo systemctl start k3s; date -u +%T; sleep 12
sudo k3s kubectl get nodes --no-headers | cut -c1-90; sudo k3s kubectl -n shop get cm after-loss 2>&1 | tail -1
. ./fn.sh; $K -n shop get pods --no-headers; $K -n shop exec deploy/db -- cat /d/f
