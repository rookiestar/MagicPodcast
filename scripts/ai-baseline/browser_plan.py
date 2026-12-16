"""Build inputs for the isolated Go fixture and real browser without scoring keys."""
import argparse
import json
from pathlib import Path
from urllib.parse import urlparse

from baseline import corpus, identity_inputs, schedule, TIMEOUT


def inputs(data):
    cases = []
    for i, (ep, sample) in enumerate(zip(data['episodes'], identity_inputs(data)), 1):
        segments = [dict(order=n, speaker=s, start_ms=t, text=x)
                    for n, s, t, x in sample['segments']]
        cases.append(dict(episode_id=i, title=ep['title'], published_date=ep['published_date'],
                          podcast_title=ep['podcast_id'], show_notes=ep['show_notes'],
                          timeline=dict(segments=segments)))
    return cases


def browser(data, origin, people, screen):
    parsed = urlparse(origin)
    if parsed.scheme != 'http' or parsed.hostname != '127.0.0.1' or not parsed.port:
        raise ValueError('Use the isolated loopback frontend')
    episodes = {e['id']: i for i, e in enumerate(data['episodes'], 1)}
    questions = []
    for q in data['questions']:
        item = {k: q[k] for k in ('id', 'selection', 'question', 'history') if k in q}
        item['episode_id'] = episodes[q['episode']]
        if q['person']:
            key = q['person']
            if type(people.get(key)) != int or people[key] <= 0:
                raise ValueError('Missing participant: ' + key)
            item['person_id'] = people[key]
        questions.append(item)
    runs = schedule(data, screen=screen)
    paired = {r['id'].rsplit('-', 1)[0] for r in runs if r['state'] == 'return'}
    plan = []
    for r in runs:
        arm = r['id'].rsplit('-', 1)[0]
        plan.append(dict(origin=origin, profile=r['profile'], device='desktop', arm=arm,
                         pair=arm in paired, browser_state='cold' if r['state']=='cold' else 'warm',
                         attempt=r['id'], question=r['question'], timeout_ms=TIMEOUT))
    return questions, plan


if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('directory', type=Path)
    parser.add_argument('--people', type=Path)
    parser.add_argument('--origin', default='http://127.0.0.1:13146')
    parser.add_argument('--screen', action='store_true')
    args = parser.parse_args()
    data = corpus()
    files = {'inputs': inputs(data)}
    if args.people:
        questions, plan = browser(data, args.origin, json.loads(args.people.read_text()), args.screen)
        files = {'questions': questions, 'plan': plan}
    args.directory.mkdir(mode=0o700, parents=True, exist_ok=True)
    for name, records in files.items():
        with (args.directory / (name + '.json')).open('x') as out:
            json.dump(records, out, ensure_ascii=False)
