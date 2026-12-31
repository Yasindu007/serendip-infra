K="sudo k3s kubectl"; URL=https://check-steady-t005-check.stage.serendipinfra.com/; S=stage-3.asia-southeast1-b.c.serendip-test-517008.internal
NS=$($K get deploy -A --no-headers | awk '$2 ~ /^steady-/{print $1}')
/tmp/steady call $URL 480s > ~/loss2-out.txt 2>&1 &
was=""; e=$((SECONDS+1560)); while [ $SECONDS -lt $e ]; do
 p=$($K get pods -n $NS --no-headers -o wide | awk '{print substr($1,length($1)-4),$2,$3,substr($(NF-2),1,7)}' | tr '\n' ';')
 w="node=$($K get node $S --no-headers | awk '{print $2}') evict=$($K get node $S -o jsonpath='{.spec.taints}' | grep -c 'unreachable","timeAdded\|NoExecute') lent=$($K get node -l serendip.dev/pool=platform,serendip.dev/serves-apps=yes --no-headers 2>/dev/null | wc -l) $p"
 [ "$w" = "$was" ] || { date -u +"%T $w"; was=$w; }
 if [ -z "$R" ] && [ $SECONDS -gt 500 ] && echo "$w" | grep -q "node=Ready.*Running stage-2"; then R=1; date -u +"%T return caller starts"; /tmp/steady call $URL 840s > ~/loss2-back.txt 2>&1 & B=$!; fi
 [ -n "$R" ] && ! kill -0 $B 2>/dev/null && break
 sleep 1; done; wait; echo OUT; cut -c1-200 ~/loss2-out.txt | head -8; echo BACK; cut -c1-200 ~/loss2-back.txt | head -8; echo ALL-DONE
