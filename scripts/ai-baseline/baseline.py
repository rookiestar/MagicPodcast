"""Offline fixture exporter and fail-closed scorecard for #633. No network."""
import argparse
import csv
import hashlib
import json
import math
from pathlib import Path

ROOT = Path(__file__).resolve().parent
SOURCE = ROOT.parents[1] / 'backend/internal/personaqa/testdata/samples.json'
MODES = {'Q': 'quick', 'B': 'balanced', 'D': 'deep'}
TIMEOUT = 180000
HISTORY = {'B06': ['谁讲了短冲刺？', '李明。'],
           'B11': ['一共几套方案？', '三套。'],
           'D09': ['底线是什么？', '核对原话。']}


def corpus():
    raw = json.loads(SOURCE.read_text())
    if raw['privacy'] != 'synthetic-only':
        raise ValueError('Expected synthetic samples')
    episodes = raw['episodes']
    segments = {}
    for index, episode in enumerate(episodes):
        episode.pop('private_notes', None)
        for row in episode['transcript_segments']:
            segments[f"{index}.{row['order']}"] = row
    with (ROOT / 'questions.tsv').open() as f:
        cases = list(csv.DictReader(f, delimiter='\t'))
    for case in cases:
        key = case['id']
        refs = case['refs'].split(',')
        rows = [segments[ref] for ref in refs]
        case['refs'] = [row['id'] for row in rows]
        case['episode'] = episodes[int(refs[-1].split('.')[0])]['id']
        case['person'] = '' if case['person'] == '-' else 'person-' + case['person']
        if case['person'] and not any(r['attribution_person_id'] == case['person'] for r in rows):
            raise ValueError(key)
        case['profile'] = MODES[key[0]]
        case['refuse'] = 'refuse' in case['mode']
        if 'selection' in case['mode']:
            case['selection'] = rows[0]['text']
        if 'follow' in case['mode']:
            case['history'] = HISTORY[key]
        if 'note' in case['mode']:
            case['synthetic_note'] = '周五发版'
    long = []
    for title, first, middle, last, wrong in json.loads((ROOT / 'long.json').read_text()):
        anchors = {1: first, 1401: middle, 2801: last}
        lines = []
        for n in range(1, 2802):
            text = anchors.get(n, f'这是{title}第{n}条现场记录，正在逐项核对材料，先不据此作出新的结论。')
            if title == '图书馆开放' and n in (1400, 1402):
                text = first
            lines.append([n, 'Speaker 1', text])
        long.append(dict(title=title, parts=[lines[:1400], lines[1400:]],
                         required=list(anchors), forbidden=wrong))
    return dict(episodes=episodes, questions=cases, long=long)


def identity_inputs(data):
    """Prepare speaker recognition inputs without identity labels or answer keys."""
    cases = []
    for episode in data['episodes']:
        labels = {}
        rows = []
        for segment in episode['transcript_segments']:
            label = labels.setdefault(segment['speaker_label'], f"Speaker {len(labels)+1}")
            rows.append([segment['order'], label, segment['start_ms'], segment['text']])
        cases.append(dict(episode=episode['id'], title=episode['title'],
                          show_notes=episode['show_notes'], segments=rows))
    return cases


# One direct, one person or comparison and one additional risk case per
# profile. Secondary balanced controls have no repeat in screening.
SCREEN_RETURN = frozenset('Q04 Q01 Q08 B02 B04 B09 D03 D02 D09'.split())


def schedule(data, candidate=False, screen=False):
    if candidate and screen:
        raise ValueError('Screening is for the existing subscription baseline only')
    runs = []
    for q in data['questions']:
        profile = q['profile']
        pairs = [(profile, False if candidate else profile != 'deep')]
        if int(q['id'][1:]) <= 6:
            if candidate:
                pairs.append((profile, True))
            if profile == 'quick':
                pairs.append(('balanced', not candidate))
        for mode, fast in pairs:
            for state in ['cold', 'return']:
                if screen and state == 'return' and (mode != profile or q['id'] not in SCREEN_RETURN):
                    continue
                runs.append(dict(id=f"{q['id']}-{mode}-{int(fast)}-{state}",
                                 profile=mode, fast=fast, state=state, question=q['id']))
    return runs


def fingerprint(data, runs):
    encoded = json.dumps([data, runs, TIMEOUT], sort_keys=True).encode()
    return hashlib.sha256(encoded).hexdigest()


def score(data, runs, result):
    if result['fingerprint'] != fingerprint(data, runs):
        raise ValueError('Wrong corpus or schedule')
    expected = {r['id']: r for r in runs}
    observed = {}
    for row in result['attempts']:
        key = row['id']
        if key in observed or key not in expected:
            raise ValueError(key)
        if row['status'] not in ('ok', 'timeout', 'failed'):
            raise ValueError(row['status'])
        if row['status'] == 'ok':
            for field in ('evidence_ms', 'answer_ms', 'done_ms'):
                v = row.get(field)
                if v is not None and (type(v) not in (int, float) or not 0 < v <= TIMEOUT):
                    raise ValueError(field)
            if not row.get('answer_ms') or not row.get('done_ms') or row['answer_ms'] > row['done_ms']:
                raise ValueError('Incomplete answer timing')
        if 'blind_pass' in row and type(row['blind_pass']) is not bool:
            raise ValueError('blind_pass')
        observed[key] = row
    groups = {}
    for key, run in expected.items():
        group = (run['profile'], run['state'], 'fast' if run['fast'] else 'standard',
                 'main' if MODES[key[0]] == run['profile'] else 'control')
        groups.setdefault('/'.join(group), []).append(observed.get(key, {}))
    report = {}
    for name, rows in groups.items():
        missing = sum(not r for r in rows)
        passed = [r for r in rows if r.get('status') == 'ok']
        stats = dict(planned=len(rows), missing=missing, successful=len(passed),
                     timeouts=sum(r.get('status') == 'timeout' for r in rows),
                     failed=sum(r.get('status') == 'failed' for r in rows),
                     blind_reviewed=sum('blind_pass' in r for r in passed),
                     blind_pass=(sum(r['blind_pass'] for r in passed)
                                 if passed and all('blind_pass' in r for r in passed) else None))
        for field in ('evidence_ms', 'answer_ms', 'done_ms'):
            values = sorted(r[field] for r in passed if r.get(field))
            stats[field] = {'observed': len(values)}
            if not missing:
                values.extend([TIMEOUT] * (len(rows) - len(values)))
                for p in (50, 90):
                    stats[field][f'p{p}'] = values[math.ceil(len(rows)*p/100)-1]
        report[name] = stats
    return report


def background(data, result):
    expected = {r['id']: r['attribution_person_id'] for e in data['episodes']
                for r in e['transcript_segments']}
    truth = {r['id']: expected[r['id']] for e in data['episodes']
             for r in e['transcript_segments'] if r['attribution_status'] == 'confirmed'}
    guesses = result.get('identities', {})
    if set(guesses) != set(expected):
        raise ValueError('Require every segment, including abstentions')
    correct = sum(value == truth.get(key) for key, value in guesses.items() if value)
    given = sum(bool(v) for v in guesses.values())
    long = result['topics']
    if set(long) != {e['title'] for e in data['long']}:
        raise ValueError('Missing long episode')
    rates = {}
    for ep in data['long']:
        hits = set(long[ep['title']])
        if len(hits) != len(long[ep['title']]) or not hits.issubset(ep['required']):
            raise ValueError('Unexpected topic anchor')
        rates[ep['title']] = len(hits)/len(ep['required'])
    return dict(precision=correct/given if given else None, recall=correct/len(truth),
                wrong=given-correct, coverage=rates)


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    options = parser.add_mutually_exclusive_group()
    options.add_argument('--candidate', action='store_true')
    options.add_argument('--screen', action='store_true')
    parser.add_argument('--export', type=Path)
    parser.add_argument('--results', type=Path)
    args = parser.parse_args()
    data = corpus()
    runs = schedule(data, args.candidate, args.screen)
    digest = fingerprint(data, runs)
    if args.export:
        with args.export.open('x') as out:
            json.dump(dict(data=data, identities_input=identity_inputs(data), runs=runs, fingerprint=digest), out, ensure_ascii=False)
    result = json.loads(args.results.read_text()) if args.results else dict(fingerprint=digest, attempts=[])
    report = dict(fingerprint=digest, runs=len(runs), groups=score(data, runs, result),
                  background=background(data, result) if 'identities' in result else None)
    print(json.dumps(report, indent=2, ensure_ascii=False))
