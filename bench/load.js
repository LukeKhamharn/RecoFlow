import http from 'k6/http';
import crypto from 'k6/crypto';
import {check} from 'k6';
import {Rate} from 'k6/metrics';
import exec from 'k6/execution';

const fallback=new Rate('recommendation_fallback');
const cacheHit=new Rate('recommendation_cache_hit');
const rate=Number(__ENV.RATE||100);
const users=Number(__ENV.USERS||100);
const eventPercent=Number(__ENV.EVENT_PERCENT||0);
const base=__ENV.BASE_URL||'http://127.0.0.1:8080';
const secret=__ENV.AUTH_SECRET||'local-demo-secret-change-before-any-public-deploy';
const label=__ENV.LABEL||'optimized';
const runId=String(Date.now());

export const options={
 scenarios:{traffic:{executor:'constant-arrival-rate',rate,timeUnit:'1s',duration:__ENV.DURATION||'30s',
                     preAllocatedVUs:50,maxVUs:300}},
 summaryTrendStats:['avg','med','p(95)','p(99)','max'],
 thresholds:{http_req_failed:['rate<0.01'],checks:['rate>0.99'],dropped_iterations:['count==0']},
};
function auth(user){const body=`${user}.${Math.floor(Date.now()/1000)+3600}`;return 'Bearer '+body+'.'+crypto.hmac('sha256',secret,body,'hex');}
export default function(){
 const n=1+Math.floor(Math.random()*users);
 const user='u_'+String(n).padStart(6,'0');
 const params={headers:{Authorization:auth(user),'Content-Type':'application/json'},timeout:'2s'};
 if(Math.random()*100<eventPercent){
  const id=`${runId}-${exec.scenario.iterationInTest}`;
  const r=http.post(base+'/v1/events',JSON.stringify({event_id:id,item_id:1+Math.floor(Math.random()*100000),kind:'click'}),params);
  check(r,{'event accepted':r=>r.status===202});
 }else{
  const r=http.get(base+'/v1/recommendations?limit=20',params);
  check(r,{'recommendation succeeds':r=>r.status===200});
  if(r.status===200){const b=r.json();fallback.add(b.source!=='personalized');cacheHit.add(b.cached);
   check(b,{'20 distinct items':b=>b.items.length===20&&new Set(b.items.map(i=>i.id)).size===20});}
 }
}
export function handleSummary(data){
 data.workload={label,rate,users,eventPercent,duration:__ENV.DURATION||'30s',model:'constant arrival rate',value:'20 item recommendations'};
 return {[`${__ENV.REPORT_DIR||'/reports'}/${label}.json`]:JSON.stringify(data,null,2),stdout:JSON.stringify({workload:data.workload,metrics:data.metrics},null,2)+'\n'};
}
