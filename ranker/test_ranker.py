import math
import unittest
import ranking_pb2 as pb
from server import Ranker, score

class Context:
    def is_active(self):return True
    def abort(self, code, message):raise ValueError(message)

class RankingTests(unittest.TestCase):
    def test_personalization_and_tie_break(self):
        q=pb.RankRequest(limit=2,now_unix=100)
        for id,affinity in [(3,.9),(2,.9),(1,.1)]:
            q.candidates.add(id=id,affinity=affinity,quality=.5,popularity=10,published_unix=100)
        r=Ranker().Rank(q,Context())
        self.assertEqual([i.id for i in r.items],[2,3])
    def test_invalid_batch(self):
        with self.assertRaises(ValueError):Ranker().Rank(pb.RankRequest(limit=0),Context())
    def test_finite_bounded_score(self):
        value=score(pb.Candidate(affinity=100,quality=100,popularity=1e20,published_unix=100),100)
        self.assertTrue(math.isfinite(value));self.assertLessEqual(value,1)

if __name__=='__main__':unittest.main()
