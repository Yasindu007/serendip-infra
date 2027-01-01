import json,sys
a,b=(json.load(open("state-%s.json"%n)) for n in sys.argv[1:3])
for k in a: print(k, "same" if a[k]==b[k] else "DIFFERS %s -> %s"%(a[k],b[k]))
