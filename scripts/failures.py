#!/usr/bin/env python3
"""Local Compose fault tests. Always restore services in finally blocks."""
import json
import pathlib
import subprocess
import time
from demo import request,wait_ready

ROOT=pathlib.Path(__file__).resolve().parents[1]
BASE='http://127.0.0.1:8080'
def compose(*args):subprocess.run(['docker','compose',*args],cwd=ROOT,check=True)
def fresh():
    status,value=request(BASE,'/v1/preferences','PUT',{'categories':[3,11]})
    assert status==200,(status,value)
def main():
    wait_ready(BASE);results={}
    try:
        compose('stop','ranker');fresh()
        status,out=request(BASE,'/v1/recommendations')
        assert status==200 and out['source']=='fallback_ranker',(status,out)
        results['ranker_unavailable']='PASS: popularity fallback, no personalized result claim'
    finally:compose('start','ranker')
    time.sleep(2)
    try:
        compose('stop','redis');fresh()
        status,out=request(BASE,'/v1/recommendations')
        assert status==200 and not out['cached'],(status,out)
        results['cache_unavailable']='PASS: uncached response'
    finally:compose('start','redis')
    try:
        compose('stop','worker')
        before=request(BASE,'/v1/recommendations')[1]['profile_revision']
        event={'event_id':f'failure-{time.time_ns()}','item_id':1,'kind':'like'}
        assert request(BASE,'/v1/events','POST',event)[0]==202
        assert request(BASE,'/v1/recommendations')[1]['profile_revision']==before
        compose('start','worker')
        until=time.monotonic()+15
        while time.monotonic()<until:
            value=request(BASE,'/v1/recommendations')[1]
            if value.get('profile_revision',0)>before:break
            time.sleep(.1)
        assert value['profile_revision']==before+1,value
        results['worker_restart']='PASS: durable backlog processed after restart'
    finally:compose('start','worker')
    try:
        compose('stop','postgres')
        assert request(BASE,'/v1/recommendations')[0]==503
        results['database_unavailable']='PASS: fails closed without authoritative user profile'
    finally:compose('start','postgres')
    wait_ready(BASE)
    (ROOT/'reports/failures.json').write_text(json.dumps(results,indent=2)+'\n')
    print(json.dumps(results,indent=2))
if __name__=='__main__':main()
