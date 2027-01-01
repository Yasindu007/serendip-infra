# sum.py NAME: outages in the web and API probes, as start and length, beside the plan's log
import sys,time
n=sys.argv[1]
for p in ('web','api'):
    rows=[l.split() for l in open(f'{n}.{p}')]; rows=[(float(a),b=='1') for a,b,_ in rows]
    bad=sum(not ok for _,ok in rows); out=[]; start=None; last=None
    for t,ok in rows:
        if not ok and start is None: start=t
        if ok and start is not None: out.append((start,t-start)); start=None
    if start: out.append((start,rows[-1][0]-start))
    print(p,len(rows),'requests',bad,'failed;',', '.join(f"{time.strftime('%T',time.gmtime(a))} {d:.1f}s" for a,d in out))
