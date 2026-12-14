import copy
import io
import os
import sys
from datetime import datetime, timedelta, timezone
from types import SimpleNamespace

import unittest
from botocore.exceptions import ClientError

sys.path.insert(0, os.path.dirname(os.path.dirname(os.path.abspath(__file__))))
import script  # noqa: E402

UTC = timezone.utc
NOW = datetime(2026, 12, 13, 5, 10, tzinfo=UTC)
CUTOFF = NOW - timedelta(hours=1)
ON = {"AWG_PUSH_INGEST": "on"}


def _match(doc, flt):
    for k, v in flt.items():
        if isinstance(v, dict):
            for op, arg in v.items():
                if op == "$exists":
                    if (k in doc) != arg:
                        return False
                else:
                    raise NotImplementedError(op)
        elif doc.get(k) != v:
            return False
    return True


class FakeColl:
    def __init__(self):
        self.docs = []
        self.fail_after = None  # bulk_write raises after N ops

    def find_one(self, flt):
        for d in self.docs:
            if _match(d, flt):
                return copy.deepcopy(d)
        return None

    def update_one(self, flt, upd, upsert=False):
        for d in self.docs:
            if _match(d, flt):
                d.update(copy.deepcopy(upd.get("$set", {})))
                return SimpleNamespace(matched_count=1)
        if upsert:
            d = {k: v for k, v in flt.items() if not isinstance(v, dict)}
            d.update(copy.deepcopy(upd.get("$setOnInsert", {})))
            d.update(copy.deepcopy(upd.get("$set", {})))
            self.docs.append(d)
        return SimpleNamespace(matched_count=0)

    def bulk_write(self, ops, ordered=True):
        for i, op in enumerate(ops):
            if self.fail_after is not None and i >= self.fail_after:
                raise RuntimeError("partial bulk failure")
            self.update_one(op._filter, op._doc, upsert=op._upsert)


class FakeDB(dict):
    def __missing__(self, name):
        self[name] = FakeColl()
        return self[name]


class FakeMongo:
    def __init__(self):
        self.db = FakeDB()

    def get_database(self, name):
        return self.db

    def __getitem__(self, name):
        return self.db


def _client_error(code):
    return ClientError({"Error": {"Code": code}}, "Op")


class FakeEvents:
    def register(self, *a, **k):
        pass

    def unregister(self, *a, **k):
        pass


class FakeS3:
    def __init__(self, supports=True, mode=None):
        self.objects = {}
        self.mode = mode  # None | "ambiguous_stored" | "ambiguous_lost"
        self.puts = 0
        shape = SimpleNamespace(members={"IfNoneMatch": 1} if supports else {})
        model = SimpleNamespace(
            operation_model=lambda n: SimpleNamespace(input_shape=shape)
        )
        self.meta = SimpleNamespace(
            service_model=model, events=FakeEvents() if not supports else None
        )

    def create_bucket(self, **kw):
        pass

    def put_object(self, **kw):
        self.puts += 1
        key = kw["Key"]
        if not key.startswith("bmkg/live/"):  # legacy staging
            self.objects[key] = (kw["Body"], {})
            return {}
        assert kw.get("IfNoneMatch") == "*"
        if key in self.objects:
            raise _client_error("PreconditionFailed")
        if self.mode == "ambiguous_lost":
            raise TimeoutError("lost")
        self.objects[key] = (kw["Body"], dict(kw["Metadata"]))
        if self.mode == "ambiguous_stored":
            raise TimeoutError("response lost")
        return {}

    def get_object(self, Bucket, Key):
        if Key not in self.objects:
            raise _client_error("NoSuchKey")
        body, meta = self.objects[Key]
        if isinstance(body, str):
            body = body.encode()
        return {"Body": io.BytesIO(body), "Metadata": meta}


def quake(minutes_ago, lon="106.8", now=NOW, **extra):
    t = (now - timedelta(minutes=minutes_ago)).strftime("%Y-%m-%dT%H:%M:%S+00:00")
    item = {
        "DateTime": t,
        "Coordinates": f"-6.1,{lon}",
        "Magnitude": "5.0",
        "Kedalaman": "10 km",
        "Wilayah": "X",
        "Potensi": "Tidak berpotensi tsunami",
    }
    item.update(extra)
    return item


def feed(*items):
    return lambda: {"Infogempa": {"gempa": list(items)}}


def sched(now, n=1):
    return script.ScheduledRun(
        script.PUSH_DAG_ID,
        f"scheduled__{n}",
        "scheduled",
        now - timedelta(minutes=1),
    )


def make_env(enabled=True, gen="g1"):
    mongo = FakeMongo()
    mongo.db["push_control"].docs.append(
        {"_id": "web_push", "generation": gen, "enabled": enabled, "cutoff_at": CUTOFF}
    )
    return mongo, FakeS3()


def run(mongo, s3, ctx, fetcher, now=NOW, env=ON):
    return script.run_pipeline(
        ctx, mongo_client=mongo, s3_client=s3, clock=lambda: now, fetcher=fetcher, env=env
    )


def quakes(mongo):
    return mongo.db["earthquakes"].docs


def run_baseline(mongo, s3):
    run(mongo, s3, sched(NOW), feed(quake(10, "1.0")))


def plan(candidates=True):
    return script.PushPlan("g", "k", CUTOFF, NOW, candidates)


class PushProvenanceTests(unittest.TestCase):
    def test_strict_time_rejects(self):
        for bad in [
            "2026-12-13T05:00:00",
            "2026-12-13 05:00:00+00:00",
            "2026-12-13",
            "2026-12-13T05:00:00.123Z",
            "2026-12-13T05:00:00+0700",
            "garbage",
            "",
            None,
            12345,
        ]:
            with self.subTest(value=bad):
                self.assertIsNone(script.parse_strict_bmkg_time(bad))


    def test_strict_time_accepts_offsets(self):
        a = script.parse_strict_bmkg_time("2026-12-13T12:00:00+07:00")
        b = script.parse_strict_bmkg_time("2026-12-13T05:00:00Z")
        assert a == b and a.utcoffset() == timedelta(0)




    def test_candidate_window_and_simulation(self):
        f = script.build_push_candidate
        assert f(quake(5), plan())["expires_at"] - f(quake(5), plan())["occurred_at"] == timedelta(minutes=30)
        assert f(quake(-1), plan()) is None  # after first fetch
        assert f(quake(31), plan()) is None  # too old at fetch
        assert f(quake(5), script.PushPlan("g", "k", NOW, NOW, True)) is None  # before cutoff
        assert f(quake(5, Wilayah="Simulasi gempa"), plan()) is None
        assert f(quake(5, simulation=True), plan()) is None
        assert f({**quake(5), "DateTime": "2026-12-13T05:05:00"}, plan()) is None
        assert f(quake(5), plan(candidates=False)) is None


    def test_manual_and_optout_runs_use_normal_ingest(self):
        mongo, s3 = make_env()
        run(mongo, s3, None, feed(quake(5)))
        manual = script.ScheduledRun(script.PUSH_DAG_ID, "manual__1", "manual", NOW)
        run(mongo, s3, manual, feed(quake(6, "2.0")))
        wrong_dag = script.ScheduledRun("other", "scheduled__1", "scheduled", NOW)
        run(mongo, s3, wrong_dag, feed(quake(7, "3.0")))
        naive = script.ScheduledRun(script.PUSH_DAG_ID, "scheduled__1", "scheduled", NOW.replace(tzinfo=None))
        run(mongo, s3, naive, feed(quake(8, "4.0")))
        run(mongo, s3, sched(NOW), feed(quake(9, "5.0")), env={})  # env off
        mongo2, s3b = make_env(enabled=False)
        run(mongo2, s3b, sched(NOW), feed(quake(9, "6.0")))  # control disabled
        assert len(quakes(mongo)) == 5 and len(quakes(mongo2)) == 1
        assert all("push_candidate" not in q for q in quakes(mongo) + quakes(mongo2))
        assert mongo.db["push_live_runs"].docs == []
        assert not any(k.startswith("bmkg/live/") for k in s3.objects)


    def test_baseline_then_candidates_without_rearming(self):
        mongo, s3 = make_env()
        run_baseline(mongo, s3)
        ctl = mongo.db["push_control"].docs[0]
        assert ctl["baseline_interval_end"] == NOW - timedelta(minutes=1)
        assert all("push_candidate" not in q for q in quakes(mongo))
        assert mongo.db["push_live_runs"].docs[0]["state"] == "succeeded"

        # baseline retry, even after completion, never adds markers
        run(mongo, s3, sched(NOW), feed(quake(10, "1.0"), quake(3, "9.0")))
        assert all("push_candidate" not in q for q in quakes(mongo))

        now2 = NOW + timedelta(minutes=5)
        run(mongo, s3, sched(now2, 2), feed(quake(10, "1.0"), quake(3, "7.0", now=now2), quake(40, "8.0", now=now2)), now=now2)
        marked = [q for q in quakes(mongo) if "push_candidate" in q]
        assert [q["location"]["coordinates"][0] for q in marked] == [7.0]
        cand = marked[0]["push_candidate"]
        assert cand["version"] == 1 and cand["generation"] == "g1"
        assert cand["run_key"] == script.compute_run_key(script.PUSH_DAG_ID, "scheduled__2")


    def test_stale_interval_not_current_gets_no_markers(self):
        mongo, s3 = make_env()
        ctx = script.ScheduledRun(script.PUSH_DAG_ID, "scheduled__1", "scheduled", NOW - timedelta(minutes=16))
        run(mongo, s3, ctx, feed(quake(5)))
        future = script.ScheduledRun(script.PUSH_DAG_ID, "scheduled__2", "scheduled", NOW + timedelta(minutes=1))
        run(mongo, s3, future, feed(quake(6, "2.0")))
        assert len(quakes(mongo)) == 2
        assert "baseline_run_key" not in mongo.db["push_control"].docs[0]
        assert mongo.db["push_live_runs"].docs == []


    def test_stale_baseline_claim_replaced_by_newer_fresh_interval(self):
        mongo, s3 = make_env()
        mongo.db["push_control"].docs[0].update(
            baseline_run_key="old", baseline_claim_interval_end=NOW - timedelta(minutes=20)
        )
        run(mongo, s3, sched(NOW, 3), feed(quake(5)))
        ctl = mongo.db["push_control"].docs[0]
        assert ctl["baseline_run_key"] == script.compute_run_key(script.PUSH_DAG_ID, "scheduled__3")
        assert ctl["baseline_interval_end"] == NOW - timedelta(minutes=1)
        # a claim still inside its window is not replaced
        mongo2, s3b = make_env()
        mongo2.db["push_control"].docs[0].update(
            baseline_run_key="old", baseline_claim_interval_end=NOW - timedelta(minutes=5)
        )
        run(mongo2, s3b, sched(NOW, 3), feed(quake(5)))
        assert mongo2.db["push_control"].docs[0]["baseline_run_key"] == "old"
        assert "push_candidate" not in quakes(mongo2)[0]


    def test_candidate_fetch_crossing_window_loads_without_provenance_on_retry(self):
        mongo, s3 = make_env()
        run_baseline(mongo, s3)
        ctx = script.ScheduledRun(
            script.PUSH_DAG_ID, "scheduled__2", "scheduled", NOW - timedelta(minutes=15)
        )
        # The candidate interval must also be newer than the completed baseline.
        mongo.db["push_control"].docs[0]["baseline_interval_end"] = NOW - timedelta(minutes=20)
        times = iter([NOW, NOW + timedelta(seconds=1)])
        result = script.run_pipeline(
            ctx, mongo_client=mongo, s3_client=s3, clock=lambda: next(times, NOW + timedelta(seconds=1)),
            fetcher=feed(quake(2, "7.0")), env=ON,
        )
        run_key = script.compute_run_key(ctx.dag_id, ctx.run_id)
        key = f"bmkg/live/{run_key}.json"
        staged = s3.objects[key]
        puts = s3.puts
        assert result["push"] == "none"
        assert len(quakes(mongo)) == 2
        assert all("push_candidate" not in q for q in quakes(mongo))
        assert mongo.db["push_live_runs"].find_one({"_id": run_key}) is None

        def must_not_fetch():
            raise AssertionError("retry must reuse the late stage")

        retry = run(mongo, s3, ctx, must_not_fetch, now=NOW + timedelta(minutes=1))
        assert retry["push"] == "none"
        assert s3.objects[key] == staged and s3.puts == puts
        assert len(quakes(mongo)) == 2
        assert all("push_candidate" not in q for q in quakes(mongo))
        assert mongo.db["push_live_runs"].find_one({"_id": run_key}) is None

    def test_late_baseline_stage_does_not_complete_and_newer_interval_recovers(self):
        mongo, s3 = make_env()
        ctx = script.ScheduledRun(
            script.PUSH_DAG_ID, "scheduled__1", "scheduled", NOW - timedelta(minutes=15)
        )
        times = iter([NOW, NOW + timedelta(seconds=1)])
        result = script.run_pipeline(
            ctx, mongo_client=mongo, s3_client=s3, clock=lambda: next(times, NOW + timedelta(seconds=1)),
            fetcher=feed(quake(2, "7.0")), env=ON,
        )
        run_key = script.compute_run_key(ctx.dag_id, ctx.run_id)
        key = f"bmkg/live/{run_key}.json"
        staged = s3.objects[key]
        puts = s3.puts
        ctl = mongo.db["push_control"].docs[0]
        assert result["push"] == "none"
        assert ctl["baseline_run_key"] == run_key
        assert "baseline_interval_end" not in ctl
        assert mongo.db["push_live_runs"].docs == []
        assert len(quakes(mongo)) == 1 and "push_candidate" not in quakes(mongo)[0]

        def must_not_fetch():
            raise AssertionError("retry must reuse the late stage")

        retry = run(mongo, s3, ctx, must_not_fetch, now=NOW + timedelta(minutes=1))
        assert retry["push"] == "none"
        assert s3.objects[key] == staged and s3.puts == puts
        assert "baseline_interval_end" not in ctl
        assert mongo.db["push_live_runs"].docs == []
        assert len(quakes(mongo)) == 1 and "push_candidate" not in quakes(mongo)[0]

        later = NOW + timedelta(minutes=2)
        newer = sched(later, 2)
        recovered = run(mongo, s3, newer, feed(quake(1, "8.0", now=later)), now=later)
        assert recovered["push"] == "baseline"
        assert ctl["baseline_run_key"] == script.compute_run_key(newer.dag_id, newer.run_id)
        assert ctl["baseline_interval_end"] == newer.interval_end
        assert len(mongo.db["push_live_runs"].docs) == 1
        assert mongo.db["push_live_runs"].docs[0]["state"] == "succeeded"
        assert len(quakes(mongo)) == 2
        assert all("push_candidate" not in q for q in quakes(mongo))

    def test_partial_upsert_retry_reuses_staged_bytes(self):
        mongo, s3 = make_env()
        run_baseline(mongo, s3)
        now2 = NOW + timedelta(minutes=5)
        ctx = sched(now2, 2)
        items = [quake(3, "7.0", now=now2), quake(2, "7.1", now=now2)]
        mongo.db["earthquakes"].fail_after = 1
        with self.assertRaises(RuntimeError):
            run(mongo, s3, ctx, feed(*items), now=now2)
        run_key = script.compute_run_key(script.PUSH_DAG_ID, "scheduled__2")
        rec = mongo.db["push_live_runs"].find_one({"_id": run_key})
        assert rec["state"] == "staged" and "completed_at" not in rec

        mongo.db["earthquakes"].fail_after = None
        later = now2 + timedelta(minutes=20)  # interval is stale now, but stage was timely

        def must_not_fetch():
            raise AssertionError("retry must reuse staged bytes")

        run(mongo, s3, ctx, must_not_fetch, now=later)
        rec2 = mongo.db["push_live_runs"].find_one({"_id": run_key})
        assert rec2["state"] == "succeeded" and rec2["sha256"] == rec["sha256"]
        assert rec2["fetched_at"] == rec["fetched_at"] == now2
        marked = [q for q in quakes(mongo) if "push_candidate" in q]
        assert len(marked) == 2


    def test_receipt_mismatch_fails_closed(self):
        mongo, s3 = make_env()
        run_baseline(mongo, s3)
        now2 = NOW + timedelta(minutes=5)
        run_key = script.compute_run_key(script.PUSH_DAG_ID, "scheduled__2")
        mongo.db["push_live_runs"].docs.append(
            {
                "_id": run_key, "generation": "g1", "sha256": "0" * 64, "state": "staged",
                "scheduled_interval_end": now2 - timedelta(minutes=1), "fetched_at": now2,
                "object_key": f"bmkg/live/{run_key}.json",
            }
        )
        with self.assertRaises(script.PushProvenanceError):
            run(mongo, s3, sched(now2, 2), feed(quake(3, "7.0", now=now2)), now=now2)
        assert all("push_candidate" not in q for q in quakes(mongo))


    def test_wrong_generation_arms_nothing_and_does_not_complete(self):
        mongo, s3 = make_env()
        run_baseline(mongo, s3)
        now2 = NOW + timedelta(minutes=5)
        ctx = sched(now2, 2)
        mongo.db["earthquakes"].fail_after = 0
        with self.assertRaises(RuntimeError):
            run(mongo, s3, ctx, feed(quake(3, "7.0", now=now2)), now=now2)
        mongo.db["earthquakes"].fail_after = None
        mongo.db["push_control"].docs[0]["generation"] = "g2"  # re-enabled
        run(mongo, s3, ctx, lambda: {}, now=now2)
        run_key = script.compute_run_key(script.PUSH_DAG_ID, "scheduled__2")
        assert mongo.db["push_live_runs"].find_one({"_id": run_key})["state"] == "staged"
        assert all("push_candidate" not in q for q in quakes(mongo))


    def test_ambiguous_write_stored_is_verified_by_readback(self):
        mongo, s3 = make_env()
        run_baseline(mongo, s3)
        s3.mode = "ambiguous_stored"
        now2 = NOW + timedelta(minutes=5)
        res = run(mongo, s3, sched(now2, 2), feed(quake(3, "7.0", now=now2)), now=now2)
        assert res["push"] == "candidate"
        assert any("push_candidate" in q for q in quakes(mongo))


    def test_ambiguous_write_lost_leaves_catalogue_unchanged(self):
        mongo, s3 = make_env()
        run_baseline(mongo, s3)
        s3.mode = "ambiguous_lost"
        now2 = NOW + timedelta(minutes=5)
        with self.assertRaises(script.PushProvenanceError):
            run(mongo, s3, sched(now2, 2), feed(quake(3, "7.0", now=now2)), now=now2)
        assert len(quakes(mongo)) == 1
        assert all("push_candidate" not in q for q in quakes(mongo))
        assert len(mongo.db["push_live_runs"].docs) == 1  # baseline only


    def test_control_changes_during_fetch_do_not_complete_run(self):
        mongo, s3 = make_env()
        run_baseline(mongo, s3)
        later = NOW + timedelta(minutes=5)
        ctx = sched(later, 2)

        def fetch_after_disable():
            mongo.db["push_control"].docs[0]["enabled"] = False
            return feed(quake(2, "7.0", now=later))()

        result = run(mongo, s3, ctx, fetch_after_disable, now=later)
        assert result["push"] == "stale_generation"
        run_key = script.compute_run_key(ctx.dag_id, ctx.run_id)
        assert mongo.db["push_live_runs"].find_one({"_id": run_key})["state"] == "staged"
        assert len(quakes(mongo)) == 2
        assert all("push_candidate" not in q for q in quakes(mongo))

    def test_enabled_scheduled_run_without_explicit_storage_fails(self):
        mongo, _ = make_env()
        with self.assertRaisesRegex(script.PushProvenanceError, "storage configuration"):
            script.run_pipeline(sched(NOW), mongo_client=mongo, env=ON, clock=lambda: NOW)
        assert quakes(mongo) == []

    def test_unsupported_conditional_put_never_overwrites(self):
        mongo, s3 = make_env()
        s3.meta.service_model = SimpleNamespace(
            operation_model=lambda n: SimpleNamespace(input_shape=SimpleNamespace(members={}))
        )
        s3.meta.events = None
        with self.assertRaises(script.PushProvenanceError):
            run(mongo, s3, sched(NOW), feed(quake(5)))
        assert not any(k.startswith("bmkg/live/") for k in s3.objects)
        assert quakes(mongo) == []