import json
import unittest
import sqlite3

from browser_plan import browser, inputs, verify_attributions
from baseline import identity_inputs, background, corpus, fingerprint, schedule, score, TIMEOUT


class BaselineTest(unittest.TestCase):
    def setUp(self):
        self.data = corpus()
        self.runs = schedule(self.data)
        self.payload = dict(fingerprint=fingerprint(self.data, self.runs), attempts=[])

    def test_attribution_preflight(self):
        db = sqlite3.connect(':memory:')
        self.addCleanup(db.close)
        db.executescript("""
            CREATE TABLE speech_attributions(episode_id,appearance_id,person_id,source_kind,source_version,fragment_order,status);
            CREATE TABLE episode_appearances(id,episode_id,person_id,source_version);
            CREATE TABLE content_search_fragments(episode_id,person_id,source_kind,source_version,fragment_order,attribution_status);
            INSERT INTO speech_attributions VALUES(2,3,3,'transcript','v1',1,'confirmed');
            INSERT INTO episode_appearances VALUES(3,2,1,'v1');
            INSERT INTO content_search_fragments VALUES(2,1,'transcript','v1',1,'confirmed');
        """)
        with self.assertRaises(ValueError):
            verify_attributions(db)
        db.execute("UPDATE speech_attributions SET person_id=1")
        verify_attributions(db)
        db.execute("DELETE FROM content_search_fragments")
        with self.assertRaises(ValueError):
            verify_attributions(db)

    def test_frozen(self):
        self.assertEqual(self.payload['fingerprint'],
                         'd0cc894d85c3f1f2d83d02374875dbe654de26c27deb18b4415c80c512ef1eb5')
        self.assertNotIn('private_notes', json.dumps(self.data))
        self.assertEqual(len(self.data['episodes']), 8)
        self.assertEqual(len(self.data['questions']), 36)
        self.assertGreaterEqual(sum(bool(q['person']) for q in self.data['questions']), 12)
        self.assertEqual(len(self.runs), 84)
        candidate = schedule(self.data, True)
        self.assertEqual(len(set(r['id'] for r in candidate)), 120)
        for mode in ('quick', 'balanced', 'deep'):
            self.assertEqual(sum(r['fast'] and r['profile'] == mode for r in candidate), 12)

    def test_failures_stay_in_denominator(self):
        rows = self.payload['attempts']
        for r in self.runs:
            rows.append(dict(id=r['id'], status='ok', answer_ms=300, done_ms=500))
        rows[0]['status'] = 'timeout'
        rows[4]['status'] = 'failed'
        cell = score(self.data, self.runs, self.payload)['quick/cold/fast/main']
        self.assertEqual((cell['planned'], cell['successful']), (12, 10))
        self.assertEqual(cell['answer_ms']['p90'], TIMEOUT)
        self.assertEqual(cell['answer_ms']['p50'], 300)
        self.assertEqual(cell['evidence_ms']['observed'], 0)
        self.assertIsNone(cell['blind_pass'])
        self.assertEqual(cell['blind_reviewed'], 0)
        rows.pop(0)
        cell = score(self.data, self.runs, self.payload)['quick/cold/fast/main']
        self.assertNotIn('p50', cell['answer_ms'])

    def test_screen_is_a_strict_subset(self):
        runs = schedule(self.data, screen=True)
        self.assertEqual(len(runs), 51)
        self.assertTrue(all(r in self.runs for r in runs))
        self.assertEqual(len({r['question'] for r in runs}), 36)
        self.assertEqual(sum(r['state'] == 'cold' for r in runs), 42)
        for mode in ('quick', 'balanced', 'deep'):
            self.assertEqual(sum(r['state'] == 'return' and r['profile'] == mode for r in runs), 3)
        with self.assertRaises(ValueError):
            score(self.data, runs, self.payload)

    def test_browser_export(self):
        self.assertEqual(len(inputs(self.data)), 8)
        people = {q['person']: i for i, q in enumerate(self.data['questions'], 1) if q['person']}
        questions, plan = browser(self.data, 'http://127.0.0.1:13146', people, True)
        self.assertEqual(len(plan), 51)
        self.assertEqual(sum(r['pair'] for r in plan), 18)
        for q in questions:
            self.assertFalse({'accepted', 'refs', 'counterexample', 'synthetic_note'} & q.keys())
        with self.assertRaises(ValueError):
            browser(self.data, 'http://127.0.0.1:13146', {}, True)
        with self.assertRaises(ValueError):
            browser(self.data, 'https://example.org', people, True)

    def test_invalid_attempts(self):
        row = dict(id=self.runs[0]['id'], status='failed')
        for bad in ([row, row], [dict(row, id='?')], [dict(row, status='ok')]):
            with self.assertRaises(ValueError):
                score(self.data, self.runs, dict(self.payload, attempts=bad))
        with self.assertRaises(ValueError):
            score(self.data, schedule(self.data, True), self.payload)

    def test_masked_speakers(self):
        inputs = identity_inputs(self.data)
        self.assertEqual(len(inputs), 8)
        self.assertNotIn('attribution', json.dumps(inputs))
        self.assertEqual([s[1] for s in inputs[6]['segments']], ['Speaker 1']*2)
        self.assertNotEqual(inputs[0]['segments'][0][1], inputs[0]['segments'][1][1])

    def test_background(self):
        data = self.data
        self.assertEqual(len(data['long']), 3)
        for e in data['long']:
            self.assertGreater(sum(len(json.dumps(p, ensure_ascii=False).encode()) for p in e['parts']), 288000)
        guesses = {r['id']: r['attribution_person_id'] if r['attribution_status']=='confirmed' else ''
                   for e in data['episodes'] for r in e['transcript_segments']}
        sample = dict(identities=guesses, topics={e['title']: e['required'][:2] for e in data['long']})
        self.assertEqual(background(data, sample)['precision'], 1)
        self.assertEqual(background(data, sample)['coverage']['配送试点'], 2/3)
        guesses['ep-mixed-label:seg-1'] = 'person-liming'
        self.assertEqual(background(data, sample)['wrong'], 1)
        guesses.popitem()
        with self.assertRaises(ValueError):
            background(data, sample)
