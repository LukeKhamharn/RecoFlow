#!/usr/bin/env python3
"""Smoke test a running deployment; only changes synthetic user u_000001."""
import argparse
import hashlib
import hmac
import json
import os
import pathlib
import time
import urllib.error
import urllib.request
import uuid

ROOT=pathlib.Path(__file__).resolve().parents[1]
SECRET=os.getenv('AUTH_SECRET','local-demo-secret-change-before-any-public-deploy')

def token(user='u_000001'):
    body=f'{user}.{int(time.time())+3600}'
    return body+'.'+hmac.new(SECRET.encode(),body.encode(),hashlib.sha256).hexdigest()

def request(base,path,method='GET',body=None,auth=True):
    headers={'Content-Type':'application/json'}
    if auth:headers['Authorization']='Bearer '+token()
    req=urllib.request.Request(base+path,data=json.dumps(body).encode() if body is not None else None,headers=headers,method=method)
    try:
        with urllib.request.urlopen(req,timeout=5) as response:return response.status,json.load(response)
    except urllib.error.HTTPError as e:return e.code,json.load(e)

def wait_ready(base):
    for _ in range(90):
        try:
            if request(base,'/readyz',auth=False)[0]==200:return
        except (OSError,ValueError):pass
        time.sleep(1)
    raise RuntimeError('API not ready; inspect docker compose logs api seed postgres')

def main():
    p=argparse.ArgumentParser();p.add_argument('--url',default=os.getenv('BASE_URL','http://127.0.0.1:8080'));args=p.parse_args();base=args.url
    wait_ready(base)
    assert request(base,'/v1/recommendations',auth=False)[0]==401
    assert request(base,'/v1/recommendations?limit=1000')[0]==400
    status,pref=request(base,'/v1/preferences','PUT',{'categories':[2,9]});assert status==200,(status,pref)
    # Startup establishes the lazy gRPC connection. Retry readiness warm-up only;
    # benchmark requests do not silently retry errors.
    for _ in range(20):
        status,first=request(base,'/v1/recommendations?limit=20')
        if status==200 and first['source']=='personalized':break
        time.sleep(.2)
    assert status==200 and first['source']=='personalized',(status,first)
    assert len(first['items'])==20 and len({i['id'] for i in first['items']})==20
    status,second=request(base,'/v1/recommendations?limit=20');assert status==200 and second['cached'],second
    assert [i['id'] for i in first['items']]==[i['id'] for i in second['items']]
    event={'event_id':str(uuid.uuid4()),'item_id':first['items'][0]['id'],'kind':'dismiss'}
    event_start=time.monotonic()
    assert request(base,'/v1/events','POST',event)[0]==202
    status,duplicate=request(base,'/v1/events','POST',event);assert status==202 and duplicate['duplicate'],duplicate
    assert request(base,'/v1/events','POST',dict(event,kind='like'))[0]==409
    deadline=time.monotonic()+15
    while time.monotonic()<deadline:
        status,updated=request(base,'/v1/recommendations?limit=20')
        if status==200 and updated['profile_revision']>first['profile_revision']:break
        time.sleep(.1)
    assert status==200 and updated['profile_revision']==first['profile_revision']+1,updated
    assert event['item_id'] not in [i['id'] for i in updated['items']],updated
    result={'status':'PASS','timestamp':time.strftime('%Y-%m-%dT%H:%M:%SZ',time.gmtime()),
            'checks':['authentication','input validation','personalized recommendations','unique items','response cache hit',
                      'durable event acceptance','duplicate recognition','payload conflict rejection','worker feature update','dismissal filtering','cache revision invalidation'],
            'profile_revision':updated['profile_revision'],'base_url':base,
            'event_visibility_seconds':time.monotonic()-event_start}
    (ROOT/'reports').mkdir(exist_ok=True)
    (ROOT/'reports/demo.json').write_text(json.dumps(result,indent=2)+'\n')
    print(json.dumps(result,indent=2))
    print('\nPASS — API, ranker, database, Redis, and worker are working together.')

if __name__=='__main__':main()
