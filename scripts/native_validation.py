#!/usr/bin/env python3
"""Build-environment harness. PGlite is a PostgreSQL/WASM substitute, not native
PostgreSQL; this run does not prove PostgreSQL locking or production performance.
Normal users should run Docker Compose + demo.py + failures.py instead.
"""
import argparse
import json
import os
import pathlib
import socket
import subprocess
import sys
import tempfile
import time

from demo import request,wait_ready

ROOT=pathlib.Path(__file__).resolve().parents[1]
parser=argparse.ArgumentParser();parser.add_argument('--pglite-js',required=True);parser.add_argument('--redis',required=True);parser.add_argument('--k6');args=parser.parse_args()
env=dict(os.environ,DATABASE_URL='postgres://postgres:postgres@127.0.0.1:15432/postgres?sslmode=disable&default_query_exec_mode=exec',
         REDIS_ADDR='127.0.0.1:16379',AUTH_SECRET='local-demo-secret-change-before-any-public-deploy')
processes={};logs=[]
base='http://127.0.0.1:8080'

def port_ready(port):
    until=time.monotonic()+30
    while time.monotonic()<until:
        try:
            with socket.create_connection(('127.0.0.1',port),timeout=.2):return
        except OSError:time.sleep(.1)
    raise RuntimeError(f'port {port} not ready')

def stop(name):
    p=processes.pop(name,None)
    if p and p.poll() is None:
        p.terminate()
        try:p.wait(timeout=5)
        except subprocess.TimeoutExpired:p.kill();p.wait()

with tempfile.TemporaryDirectory(prefix='recoflow-validation-') as folder:
    folder=pathlib.Path(folder)
    def start(name,command,extra=None):
        log=open(folder/(name+'.log'),'a');logs.append(log)
        processes[name]=subprocess.Popen(command,cwd=ROOT,env=dict(env,**(extra or {})),stdout=log,stderr=log)
    try:
        start('db',['node',args.pglite_js,'-p','15432','-m','64'])
        start('redis',[args.redis,'--bind','127.0.0.1','--port','16379','--save','','--appendonly','no'])
        port_ready(15432);port_ready(16379)
        subprocess.run([str(ROOT/'bin/recoflow'),'seed'],env=env,cwd=ROOT,check=True,timeout=90)
        start('ranker',[sys.executable,str(ROOT/'ranker/server.py')]);port_ready(50051)
        start('api',[str(ROOT/'bin/recoflow'),'api']);wait_ready(base)
        start('worker',[str(ROOT/'bin/recoflow'),'worker'])
        subprocess.run([sys.executable,'scripts/demo.py'],env=env,cwd=ROOT,check=True,timeout=60)
        results={}
        stop('ranker');assert request(base,'/v1/preferences','PUT',{'categories':[3]})[0]==200
        code,value=request(base,'/v1/recommendations');assert code==200 and value['source']=='fallback_ranker',(code,value)
        results['ranker_unavailable']='passed'
        start('ranker',[sys.executable,str(ROOT/'ranker/server.py')],{'RANK_DELAY_MS':'200'});port_ready(50051);time.sleep(.5)
        assert request(base,'/v1/preferences','PUT',{'categories':[4]})[0]==200
        code,value=request(base,'/v1/recommendations');assert code==200 and value['source']=='fallback_ranker',(code,value)
        results['ranker_deadline']='passed'
        stop('ranker');start('ranker',[sys.executable,str(ROOT/'ranker/server.py')]);port_ready(50051);time.sleep(1)
        stop('redis');assert request(base,'/v1/preferences','PUT',{'categories':[5]})[0]==200
        code,value=request(base,'/v1/recommendations');assert code==200 and not value['cached'],(code,value)
        results['redis_unavailable']='passed'
        start('redis',[args.redis,'--bind','127.0.0.1','--port','16379','--save','','--appendonly','no']);port_ready(16379)
        stop('worker');before=request(base,'/v1/recommendations')[1]['profile_revision']
        ev={'event_id':f'native-{time.time_ns()}','item_id':1,'kind':'like'}
        assert request(base,'/v1/events','POST',ev)[0]==202
        assert request(base,'/v1/recommendations')[1]['profile_revision']==before
        start('worker',[str(ROOT/'bin/recoflow'),'worker'])
        deadline=time.monotonic()+10
        while time.monotonic()<deadline:
            code,value=request(base,'/v1/recommendations')
            if code==200 and value['profile_revision']>before:break
            time.sleep(.1)
        assert value['profile_revision']==before+1,value
        results['durable_worker_backlog']='passed'
        stop('worker')
        # Test transactional semantics, but PGlite multiplexing is not a substitute
        # for native PostgreSQL contention/crash validation.
        subprocess.run(['go','test','-race','./internal/db','-run','TestEventTransactions','-count=1'],env=dict(env,TEST_DATABASE_URL=env['DATABASE_URL']),cwd=ROOT,check=True,timeout=90)
        results['event_transaction_integration']='passed with PGlite limitation'
        if args.k6:
            for mode in ('baseline','optimized'):
                stop('api');start('api',[str(ROOT/'bin/recoflow'),'api'],{'BASELINE':str(mode=='baseline').lower()});wait_ready(base)
                for _ in range(3):request(base,'/v1/recommendations');time.sleep(.1)
                output=ROOT/'reports'/f'validation-{mode}.log'
                with output.open('w') as log:
                    subprocess.run([args.k6,'run','bench/load.js'],cwd=ROOT,
                                   env=dict(env,RATE='20',DURATION='10s',USERS='25',EVENT_PERCENT='0',LABEL='validation-'+mode,REPORT_DIR=str(ROOT/'reports')),
                                   stdout=log,stderr=subprocess.STDOUT,check=True,timeout=60)
            results['k6_workload']='passed at 20 arrivals/second for 10 seconds per mode; PGlite validation only'
        stop('db');code,value=request(base,'/v1/recommendations');assert code==503,(code,value)
        results['database_unavailable']='passed'
        results['environment']='Linux; Go API, Python gRPC ranker, Redis 7.4.6, PGlite PostgreSQL/WASM over TCP; NOT Docker/native PostgreSQL/AWS'
        (ROOT/'reports/native-validation.json').write_text(json.dumps(results,indent=2)+'\n')
        print(json.dumps(results,indent=2))
    except Exception:
        for f in folder.glob('*.log'):print(f'--- {f.name} ---\n{f.read_text()[-3500:]}')
        raise
    finally:
        for name in list(processes):stop(name)
        for log in logs:log.close()
