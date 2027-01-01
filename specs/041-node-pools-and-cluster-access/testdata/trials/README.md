# T001's trials

On a throwaway cluster of four machines with the Kubernetes Serendip installs. Results: `../t001-results.md`. In Git Bash:

1. The cluster, with a kubeconfig of its own, so your current one isn't touched:

   ```
   k3d cluster create t041 --image rancher/k3s:v1.36.4-k3s1 --servers 1 --agents 3 --no-lb \
     --kubeconfig-update-default=false --kubeconfig-switch-context=false \
     --k3s-arg "--disable=traefik,metrics-server,servicelb@server:0" -p "31480:31480@agent:0:direct"
   ```

   On this PC the API's random port was shared with another Windows program and a third of the calls failed. A relay container
   on a fixed port (nginx `stream` on the network `k3d-t041`, `127.0.0.1:36443`) ended that. Name the kubeconfig `k.yaml`.
2. Labels: `agent-0` is `trial/pool=platform`, `agent-1` `apps`, `agent-2` `special`; each also has `trial/serves-<its pool>=yes`. The server
   has the taint `trial/control-plane=:NoSchedule`.
3. `placement.sh`, with `placement.yaml` and `placement-apps.yaml` applied.
4. `return.sh`: plain Deployments. `steady/` is the app and the caller; its image is `trial/steady:1`, on `agent-0` and `agent-1`, and its binary is `/steady` on the server.
5. `platform/`: `install`, `type`, `app <copies>`; then `openchoreo.sh back|stuck|two|lost`.
6. `access.sh <folder of k.yaml> <binary of proxy/>`.

Afterwards: `k3d cluster delete t041`.

## T006's

- `gateway/cut.py <kubeconfig> <seconds> <out>`: one machine of the kind cluster cut off under several gateway settings at once. `cut4.txt` and `cut5.txt` are its valid runs; in `cut4.txt` a few connections were refused before the cut, by an old gateway pod still stopping. `retries.py` reads Envoy's `config_dump` and lists every way it sends a request again.
- `staging-loss/`: `apps.py` makes the three apps, `cut.sh` switches a machine's network off and notes what runs there, `watch.sh` calls the apps and notes their copies; `loss.txt` is what they saw.
- `steady/` also has `/broken`, `/number` and the `numbers` caller; `SILENT=yes` never opens its port.
