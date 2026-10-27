#!/usr/bin/env python3
"""Push application images and run a seed task in ALREADY provisioned AWS resources."""
import json
import pathlib
import subprocess
import time

ROOT=pathlib.Path(__file__).resolve().parents[1]
def run(args,**kw):return subprocess.run(args,cwd=ROOT,check=True,**kw)
def aws(*args):return json.loads(subprocess.check_output(['aws',*args,'--region',cfg['region'],'--output','json'],cwd=ROOT))
cfg=json.loads(subprocess.check_output(['terraform','-chdir=infra/aws','output','-json','deployment'],cwd=ROOT))
registry=cfg['api_repository'].split('/')[0]
password=subprocess.check_output(['aws','ecr','get-login-password','--region',cfg['region']])
run(['docker','login','--username','AWS','--password-stdin',registry],input=password)
for kind,file in [('api','Dockerfile'),('ranker','ranker/Dockerfile')]:
    image=cfg[kind+'_repository']+':'+cfg['image_tag']
    run(['docker','buildx','build','--platform','linux/amd64','-f',file,'-t',image,'--push','.'])
network={'awsvpcConfiguration':{'subnets':cfg['subnets'],'securityGroups':[cfg['security_group']],'assignPublicIp':'ENABLED'}}
overrides={'containerOverrides':[{'name':'api','command':['seed']}]}
result=aws('ecs','run-task','--cluster',cfg['cluster'],'--task-definition',cfg['task_definition'],'--launch-type','FARGATE','--platform-version','1.4.0','--network-configuration',json.dumps(network),'--overrides',json.dumps(overrides))
if result.get('failures') or not result.get('tasks'):raise RuntimeError(result)
arn=result['tasks'][0]['taskArn']
deadline=time.monotonic()+600
while time.monotonic()<deadline:
    task=aws('ecs','describe-tasks','--cluster',cfg['cluster'],'--tasks',arn)['tasks'][0]
    if task['lastStatus']=='STOPPED':
        api=next(c for c in task['containers'] if c['name']=='api')
        if api.get('exitCode')!=0:raise RuntimeError('Seed failed. Inspect /ecs/recoflow logs: '+json.dumps(task))
        print('Images published; seed completed. Set desired_count=2 in terraform.tfvars, review terraform plan, then apply.')
        break
    time.sleep(5)
else:raise RuntimeError('Seed task did not stop in 10 minutes. Inspect ECS before retrying.')
