"""A deterministic scoring service, not a trained ML model."""
import concurrent.futures
import math
import os
import signal
import threading
import time

import grpc
import ranking_pb2 as pb
import ranking_pb2_grpc as rpc

VERSION = 'weighted-v1'

def score(candidate, now):
    age_days = max(0, now-candidate.published_unix)/86400
    return (.45*max(0,min(1,candidate.affinity))
            + .25*min(1,math.log1p(max(0,candidate.popularity))/math.log1p(10000))
            + .20*math.exp(-age_days/180)
            + .10*max(0,min(1,candidate.quality)))

class Ranker(rpc.RankerServicer):
    def Rank(self, request, context):
        if not 1 <= request.limit <= 50 or len(request.candidates)>300:
            context.abort(grpc.StatusCode.INVALID_ARGUMENT,'invalid batch or limit')
        # Only configured at process startup, for reproducible failure tests.
        until=time.monotonic()+int(os.getenv('RANK_DELAY_MS','0'))/1000
        while time.monotonic()<until:
            if not context.is_active():
                context.abort(grpc.StatusCode.CANCELLED,'cancelled')
            time.sleep(.002)
        ranked=[]
        for c in request.candidates:
            if not context.is_active():
                context.abort(grpc.StatusCode.CANCELLED,'cancelled')
            if not all(math.isfinite(v) for v in (c.affinity,c.popularity,c.quality)):
                context.abort(grpc.StatusCode.INVALID_ARGUMENT,'nonfinite feature')
            ranked.append(pb.RankedItem(id=c.id,score=score(c,request.now_unix)))
        ranked.sort(key=lambda i:(-i.score,i.id))
        return pb.RankResponse(items=ranked[:request.limit],version=VERSION)

def main():
    server=grpc.server(concurrent.futures.ThreadPoolExecutor(max_workers=8),maximum_concurrent_rpcs=64,
                       options=[('grpc.max_receive_message_length',1024*1024)])
    rpc.add_RankerServicer_to_server(Ranker(),server)
    address=os.getenv('RANK_ADDR','127.0.0.1:50051')
    if server.add_insecure_port(address)==0:
        raise RuntimeError('cannot bind '+address)
    server.start()
    print('ranker listening on '+address,flush=True)
    stopped=threading.Event()
    def stop(*_):
        server.stop(2).wait();stopped.set()
    signal.signal(signal.SIGTERM,stop);signal.signal(signal.SIGINT,stop)
    stopped.wait()

if __name__=='__main__':main()
