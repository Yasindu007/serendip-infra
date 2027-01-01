# apip.py OUT SECONDS: asks the API server /readyz with the admin certificate, 2 a second
import ssl,sys,time,urllib.request,re,base64,os
kc=open('kc').read(); g=lambda k: base64.b64decode(re.search(k+': (\\S+)',kc).group(1))
os.umask(0o077); open('c.pem','wb').write(g('client-certificate-data')+b'\n'+g('client-key-data')); open('ca.pem','wb').write(g('certificate-authority-data'))
c=ssl.create_default_context(cafile='ca.pem'); c.load_cert_chain('c.pem'); end=time.time()+float(sys.argv[2])
with open(sys.argv[1],'w') as o:
    while time.time()<end and not os.path.exists('stop-api'):
        t=time.time()
        try: ok=int(urllib.request.urlopen('https://127.0.0.1:6443/readyz',context=c,timeout=3).status==200)
        except Exception: ok=0
        o.write(f'{t:.1f} {ok} 0\n'); o.flush(); time.sleep(max(0,.5-(time.time()-t)))
