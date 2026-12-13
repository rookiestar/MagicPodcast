import assert from 'node:assert/strict';
import test from 'node:test';
import { execFile, spawn } from 'node:child_process';
import { promisify } from 'node:util';
import { mkdtemp, mkdir, writeFile, readFile, rm, chmod, readdir } from 'node:fs/promises';
import { existsSync } from 'node:fs';
import { tmpdir } from 'node:os';
import path from 'node:path';
import { fileURLToPath } from 'node:url';
import { capture, observationDuration, observe } from '../observe-production-release.mjs';
const exec = promisify(execFile);
const root = path.resolve(path.dirname(fileURLToPath(import.meta.url)), '../..');
const scripts = path.join(root, 'scripts');
async function run(cmd, args, options = {}) {
  try { return { ...(await exec(cmd, args, { timeout: 20000, ...options })), code: 0 }; }
  catch (e) { return { stdout: e.stdout ?? '', stderr: e.stderr ?? '', code: e.code, signal: e.signal }; }
}
async function temp(t) { const p = await mkdtemp(path.join(tmpdir(), 'release-reliability-')); t.after(() => rm(p, { recursive: true, force: true })); return p; }
async function until(fn) { for (let i = 0; i < 200; i++) { if (await fn()) return; await new Promise(r => setTimeout(r, 25)); } throw new Error('fixture did not reach expected state'); }
const now = '2026-09-13T00:00:00Z';

const observationRun = { runId: '1548', runAttempt: '2' };
const observationSha = 'abc1234'.padEnd(40, '0');
const observationReady = {
  status: 'ok', database: 'ok', data_profile: 'production', build_mode: 'release',
  release_id: '20261206T093039Z-abc1234-10378', frontend_build_id: 'build-id',
};
const processIdentity = { pid: '11923', startedAt: 'Sun Dec  6 17:32:25 2026' };

test('baseline capture recovers from transient readiness failures', async () => {
  const requests = [];
  const delays = [];
  const messages = [];
  const baseline = await capture(observationRun, observationSha, {
    readProcess: async () => processIdentity,
    get: async (...args) => {
      requests.push(args);
      if (requests.length === 1) throw new DOMException('The operation was aborted due to timeout', 'TimeoutError');
      if (requests.length === 2) throw Object.assign(new Error('HTTP 503'), { status: 503 });
      return observationReady;
    },
    delay: async ms => { delays.push(ms); },
    log: message => messages.push(message),
  });
  assert.deepEqual(baseline, {
    ...observationRun, sha: observationSha, releaseId: observationReady.release_id,
    frontendBuildId: observationReady.frontend_build_id, ...processIdentity,
  });
  assert.deepEqual(requests, Array.from({ length: 3 }, () => ['http://127.0.0.1:8080/ready', 'json', 5000]));
  assert.deepEqual(delays, [1000, 1000]);
  assert.equal(messages.length, 2);
  assert.match(messages[0], /attempt 1\/3.*timeout.*Retrying/);
  assert.match(messages[1], /attempt 2\/3.*HTTP 503.*Retrying/);
});

test('baseline capture reports a persistent readiness failure after three attempts', async () => {
  let requests = 0;
  let delays = 0;
  await assert.rejects(capture(observationRun, observationSha, {
    readProcess: async () => processIdentity,
    get: async () => {
      requests++;
      throw new DOMException('The operation was aborted due to timeout', 'TimeoutError');
    },
    delay: async () => { delays++; },
    log: () => {},
  }), /attempt 3\/3.*timeout/);
  assert.equal(requests, 3);
  assert.equal(delays, 2);
});

test('baseline capture stops on a wrong version or a replaced backend', async () => {
  const readProcess = async () => processIdentity;
  const unexpectedRetry = () => assert.fail('Should not retry a wrong version');
  await assert.rejects(capture(observationRun, observationSha, {
    readProcess, delay: unexpectedRetry,
    get: async () => ({ ...observationReady, release_id: '20261206T093039Z-add4321-10378' }),
  }), /baseline is invalid/);

  let restarted = false;
  let requests = 0;
  await assert.rejects(capture(observationRun, observationSha, {
    readProcess: async () => restarted ? { ...processIdentity, startedAt: 'new start time' } : processIdentity,
    get: async () => {
      requests++;
      throw new DOMException('The operation was aborted due to timeout', 'TimeoutError');
    },
    delay: async () => { restarted = true; },
    log: () => {},
  }), /Backend process changed/);
  assert.equal(requests, 1);
});

test('post-deploy observation checks the original process and four requests over a full minute', async () => {
  const run = observationRun;
  const sha = observationSha;
  const ready = observationReady;
  let elapsed = 0;
  const readProcess = async () => processIdentity;
  const get = async (url) => {
    if (url.endsWith('/ready')) return ready;
    if (url.endsWith('/summary')) return { success: true, data: { counts: {} } };
    assert.ok(url.endsWith('/discovery'));
    return `<script src="/__magicpodcast/releases/${ready.release_id}/_next/static/page.js"></script>`;
  };
  const baseline = await capture(run, sha, { readProcess, get });
  const clock = { now: () => elapsed, delay: async ms => { elapsed += ms; }, log: () => {} };
  assert.deepEqual(await observe(baseline, run, { ...clock, readProcess, get }), {
    passed: 84, total: 84, elapsed: 60, failures: [],
  });
  await assert.rejects(observe(baseline, { ...run, runAttempt: '1' }), /different workflow run/);

  elapsed = 0;
  const successor = '20261206T093056Z-cab4321-11041';
  assert.deepEqual(await observe(baseline, run, {
    ...clock,
    readProcess: async () => ({ ...processIdentity, pid: '12001' }),
    get: async url => url.endsWith('/ready')
      ? { ...ready, release_id: successor, frontend_build_id: 'next-build' }
      : get(url),
  }), { supersededBy: successor });
  assert.equal(elapsed, 0);

  elapsed = 0;
  const result = await observe(baseline, run, {
    ...clock,
    readProcess: async () => elapsed < 30_000 ? processIdentity : { ...processIdentity, startedAt: 'new start time' },
    get: async url => {
      if (elapsed === 12_000 && url.endsWith('/summary')) throw new Error('HTTP 502');
      return get(url);
    },
  });
  assert.equal(result.passed, 83);
  assert.equal(result.elapsed, 60);
  assert.match(result.failures[0], /\+12s.*HTTP 502/);
  assert.match(result.failures[1], /\+30s backend process: Backend process changed/);
  assert.match(result.failures.at(-1), /\+60s backend process/);
});

test('the short observation checks its final round and preserves the same request coverage', async () => {
  let elapsed = 0;
  const get = async url => {
    if (url.endsWith('/ready')) return observationReady;
    if (url.endsWith('/summary')) return { success: true, data: { counts: {} } };
    return `/__magicpodcast/releases/${observationReady.release_id}/_next/static/page.js`;
  };
  const baseline = await capture(observationRun, observationSha, { readProcess: async () => processIdentity, get });
  const result = await observe(baseline, observationRun, {
    observationSeconds: 30,
    readProcess: async () => elapsed < 30_000 ? processIdentity : { ...processIdentity, startedAt: 'restarted' },
    get,
    now: () => elapsed,
    delay: async ms => { elapsed += ms; },
    log: () => {},
  });
  assert.deepEqual(result, {
    passed: 44, total: 44, elapsed: 30,
    failures: ['+30s backend process: Backend process changed (expected PID 11923, observed 11923)'],
  });
  await assert.rejects(observe(baseline, observationRun, { observationSeconds: 15 }), /30 or 60/);
});

test('only a forward release consisting of eligible UI files can shorten observation', async t => {
  const directory = await temp(t);
  const git = async (...args) => (await exec('git', args, { cwd: directory })).stdout.trim();
  await git('init', '-q');
  const commit = async () => {
    await git('add', '-A');
    await git('-c', 'user.name=Fixture', '-c', 'user.email=fixture@example.com', '-c', 'commit.gpgsign=false',
      'commit', '-qm', 'fixture change');
    return git('rev-parse', 'HEAD');
  };
  await mkdir(path.join(directory, 'backend'));
  await mkdir(path.join(directory, 'frontend/src/components'), { recursive: true });
  await writeFile(path.join(directory, 'backend/api.go'), 'initial');
  const original = await commit();
  await writeFile(path.join(directory, 'frontend/src/components/Example.tsx'), 'UI change');
  const uiOnly = await commit();
  await writeFile(path.join(directory, 'backend/api.go'), 'backend change');
  const backendChange = await commit();
  assert.equal(await observationDuration(directory, original, uiOnly), 30);
  assert.equal(await observationDuration(directory, original, backendChange), 60);
  assert.equal(await observationDuration(directory, uiOnly, original), 60);
  assert.equal(await observationDuration(directory, uiOnly, uiOnly), 60);
  assert.equal(await observationDuration(directory, 'a'.repeat(40), uiOnly), 60);
});

test('CI sends only the selected merged commit for approval, once per CI run', async t => {
  const directory = await temp(t);
  const workflow = await readFile(path.join(root, '.github/workflows/ci.yml'), 'utf8');
  const command = workflow.split('name: Request approval for the selected main commit')[1]
    .split('run: |\n')[1];
  const calls = path.join(directory, 'dispatches');
  await writeFile(path.join(directory, 'gh'), [
    '#!/bin/bash',
    'if [ "$1" = api ]; then printf "%s\\n" "$FIXTURE_PRS"; else printf "%s\\n" "$*" >> "$FIXTURE_CALLS"; fi',
    '',
  ].join('\n'), { mode: 0o755 });
  const pr = { merged_at: '2026-12-12T12:00:00Z', base: { ref: 'main' }, merge_commit_sha: observationSha,
    labels: [{ name: 'production-release' }] };
  for (const [pull, attempt, shouldDispatch] of [
    [pr, '1', true],
    [{ ...pr, labels: [] }, '1', false],
    [{ ...pr, base: { ref: 'other' } }, '1', false],
    [{ ...pr, merged_at: null }, '1', false],
    [{ ...pr, merge_commit_sha: 'b'.repeat(40) }, '1', false],
    [pr, '2', false],
  ]) {
    await writeFile(calls, '');
    const result = await run('bash', ['-c', command], {
      env: {
        ...process.env, PATH: directory + ':' + process.env.PATH,
        FIXTURE_PRS: JSON.stringify([[pull]]), FIXTURE_CALLS: calls,
        GITHUB_RUN_ATTEMPT: attempt, GITHUB_REPOSITORY: 'test/repo', GITHUB_SHA: observationSha,
      },
    });
    assert.equal(result.code, 0, result.stderr);
    const dispatched = await readFile(calls, 'utf8');
    assert.equal(dispatched, shouldDispatch
      ? `workflow run production-deploy.yml --repo test/repo --ref main -f commit_sha=${observationSha} -f observation=short\n`
      : '');
  }
});

test('the observation job reads from the original deploy attempt on the same runner', async t => {
  const directory = await temp(t);
  const workflow = await readFile(path.join(root, '.github/workflows/production-deploy.yml'), 'utf8');
  const command = workflow.split('name: Verify original backend and production requests after runner cleanup')[1]
    .split('run: |\n')[1];
  const argsFile = path.join(directory, 'observed');
  await writeFile(path.join(directory, 'observe.mjs'), [
    "import { writeFileSync } from 'node:fs';",
    'writeFileSync(process.env.FIXTURE_ARGS, JSON.stringify([process.env.DEPLOY_RUN_ATTEMPT, ...process.argv.slice(2)]));',
  ].join('\n'));
  const environment = {
    ...process.env, OBSERVATION_DIR: directory, DEPLOY_RUN_ID: '42', DEPLOY_RUN_ATTEMPT: '1',
    GITHUB_RUN_ATTEMPT: '2', OBSERVATION_SECONDS: '30', DEPLOY_RUNNER: 'producer',
    FIXTURE_ARGS: argsFile,
  };
  const mismatch = await run('bash', ['-c', command], { env: { ...environment, RUNNER_NAME: 'different' } });
  assert.notEqual(mismatch.code, 0);
  assert.equal(existsSync(argsFile), false);
  const same = await run('bash', ['-c', command], { env: { ...environment, RUNNER_NAME: 'producer' } });
  assert.equal(same.code, 0, same.stderr);
  assert.deepEqual(JSON.parse(await readFile(argsFile, 'utf8')), ['1', 'observe', path.join(directory, 'backend.json'), '30']);
});

test('service launchers remove only the runner process marker', async t => {
  const dir = await temp(t);
  const source = await readFile(path.join(scripts, 'start.sh'), 'utf8');
  const launchers = source.match(/^start_(?:frontend|backend)_server\(\) \{[\s\S]*?^\}/gm);
  assert.equal(launchers?.length, 2);
  const calls = path.join(dir, 'calls');
  const launcher = [
    '#!/bin/bash',
    'printf "%s|%s|%s|%s\\n" "${0##*/}" "${RUNNER_TRACKING_ID+present}" "$MAGICPODCAST_RELEASE_ID" "$*" >> "$calls"',
  ].join('\n');
  for (const tool of ['screen', 'nohup']) {
    await writeFile(path.join(dir, tool), launcher, { mode: 0o755 });
  }
  const command = [
    'set -euo pipefail',
    'command() { [ "$launch_tool" = screen ]; }',
    'stop_screen_session() { :; }',
    ...launchers,
    'start_backend_server',
    'start_frontend_server',
    'wait',
    'test "$RUNNER_TRACKING_ID" = test-runner-owner',
  ].join('\n');
  for (const tool of ['screen', 'nohup']) {
    for (const mode of ['production', 'development']) {
      await writeFile(calls, '');
      const result = await run('bash', ['-c', command], {
        env: {
          ...process.env, PATH: `${dir}:${process.env.PATH}`, calls, launch_tool: tool,
          RUNNER_TRACKING_ID: 'test-runner-owner', MAGICPODCAST_RELEASE_ID: 'fixture-release',
          BACKEND_LOG: path.join(dir, 'backend.log'), FRONTEND_LOG: path.join(dir, 'frontend.log'),
          BACKEND_PID_FILE: path.join(dir, 'backend.pid'), FRONTEND_PID_FILE: path.join(dir, 'frontend.pid'),
          BACKEND_DIR: dir, FRONTEND_DIR: dir, BACKEND_SCREEN_SESSION: 'fixture-backend',
          FRONTEND_SCREEN_SESSION: 'fixture-frontend', FRONTEND_MODE: mode,
        },
      });
      assert.equal(result.code, 0, result.stderr);
      const recorded = (await readFile(calls, 'utf8')).trim().split('\n');
      assert.equal(recorded.length, 2);
      assert.ok(recorded.every(line => line.startsWith(`${tool}||fixture-release|`)), recorded.join('\n'));
      assert.ok(recorded.some(line => line.includes('exec ./api')));
      assert.ok(recorded.some(line => line.includes(`exec npm run ${mode === 'production' ? 'start' : 'dev'}`)));
    }
  }
});
function heartbeat() {
  return { runs: { workflow_runs: [{ id: 1, status: 'completed', conclusion: 'success', created_at: '2026-09-12T23:40:00Z', updated_at: '2026-09-12T23:41:00Z' }] },
    jobs: { jobs: [{ run_id: 1, runner_id: 7, conclusion: 'success', completed_at: '2026-09-12T23:41:00Z', labels: ['magicpodcast-production'] }] },
    runners: { runners: [{ id: 7, status: 'online', busy: false, labels: [{ name: 'magicpodcast-production' }] }] } };
}
for (const [name, change, classification, code] of [
  ['fresh execution', () => {}, 'recent_execution', 0],
  ['offline despite old success', d => { d.runners.runners[0].status = 'offline'; }, 'offline', 1],
  ['queued heartbeat', d => { d.runs.workflow_runs[0].status = 'queued'; }, 'queued', 0],
  ['executing heartbeat', d => { d.runs.workflow_runs[0].status = 'in_progress'; }, 'executing', 0],
  ['completed heartbeat failure', d => { d.runs.workflow_runs[0].conclusion = 'failure'; }, 'heartbeat_failed', 1],
  ['Actions API unavailable', d => { d.runs = null; }, 'unknown', 1],
  ['runner permission denied with recent job', d => { d.runners = null; }, 'recent_execution', 0],
  ['different runner success', d => { d.jobs.jobs[0].runner_id = 8; }, 'unknown', 1],
  ['wrong run identity', d => { d.jobs.jobs[0].run_id = 2; d.runners = null; }, 'unknown', 1],
  ['future timestamps', d => { d.runs.workflow_runs[0].created_at = '2099-01-01'; }, 'unknown', 1],
  ['missing jobs with online runner', d => { d.jobs = null; }, 'unknown', 1],
  ['wrong job with online runner', d => { d.jobs.jobs[0].run_id = 99; }, 'unknown', 1],
  ['unknown workflow status', d => { d.runs.workflow_runs[0].status = 'unexpected'; }, 'unknown', 1],
  ['contradictory times', d => { d.runs.workflow_runs[0].updated_at = '2026-09-12T20:00:00Z'; }, 'unknown', 1],
  ['no heartbeat', d => { d.runs.workflow_runs = []; }, 'unknown', 1],
  ['stale but directly online', d => { d.jobs.jobs[0].completed_at = '2026-09-12T13:27:19Z'; d.runs.workflow_runs[0].created_at = '2026-09-12T13:26:56Z'; }, 'scheduling_delay', 0],
  ['stale and no runner permission', d => { d.jobs.jobs[0].completed_at = '2026-09-12T13:27:19Z'; d.runners = null; }, 'unknown', 1],
  ['stale queued job', d => { d.runs.workflow_runs[0].created_at = '2026-09-12T13:26:56Z'; d.runs.workflow_runs[0].status = 'queued'; }, 'queued', 1],
]) {
  test(`runner evidence: ${name}`, async t => {
    const dir = await temp(t), data = heartbeat(); change(data);
    await writeFile(path.join(dir, 'input.json'), JSON.stringify(data));
    const r = await run(process.execPath, [path.join(scripts, 'production-runner-health.mjs'), '--input', path.join(dir, 'input.json'), '--now', now]);
    assert.equal(r.code, code, r.stderr); const out = JSON.parse(r.stdout);
    assert.equal(out.classification, classification); assert.equal(out.service_health, 'not_checked');
  });
}

async function runnerApiFixture(t, { failedEndpoint = 'runners', status = 200, invalidResponse = false, timeout = false, runnerStatus = 'online', dedicatedToken = true, headers = [], message = 'test-secret-in-API-body' } = {}) {
  const dir = await temp(t), data = heartbeat();
  data.runners.runners[0].status = runnerStatus;
  const calls = path.join(dir, 'calls.jsonl'), summary = path.join(dir, 'summary.md');
  const fixture = { data, failedEndpoint, status, invalidResponse, timeout, calls, headers, message };
  await writeFile(path.join(dir, 'gh'), `#!${process.execPath}
const fs = require('node:fs');
const fixture = ${JSON.stringify(fixture)};
const endpoint = process.argv.at(-1);
const kind = endpoint.includes('/runners?') ? 'runners' : endpoint.includes('/jobs') ? 'jobs' : 'runs';
fs.appendFileSync(fixture.calls, JSON.stringify({ kind, actionsToken: process.env.GH_TOKEN === 'test-actions-token', runnerToken: process.env.GH_TOKEN === 'test-runner-token' }) + '\\n');
if (kind === fixture.failedEndpoint && fixture.timeout) {
  setTimeout(() => process.exit(1), 10000);
} else {
  const status = kind === fixture.failedEndpoint ? fixture.status : 200;
  const body = status === 200 ? JSON.stringify(fixture.data[kind]) : JSON.stringify({ message: fixture.message });
  const headers = kind === fixture.failedEndpoint ? fixture.headers : [];
  if (process.argv.includes('--include')) process.stdout.write(['HTTP/2.0 ' + status + ' Response', 'X-Test: test-secret-in-header', ...headers].join('\\r\\n') + '\\r\\n\\r\\n');
  process.stdout.write(kind === fixture.failedEndpoint && fixture.invalidResponse ? 'test-secret-invalid-JSON' : body);
  if (status !== 200) { process.stderr.write('test-secret-in-stderr'); process.exitCode = 1; }
}
`);
  await chmod(path.join(dir, 'gh'), 0o755);
  const env = { ...process.env, PATH: `${dir}:${process.env.PATH}`, GITHUB_REPOSITORY: 'rookiestar/MagicPodcast',
    GH_TOKEN: 'test-actions-token', RUNNER_STATUS_READ_TOKEN: dedicatedToken ? 'test-runner-token' : '', GITHUB_STEP_SUMMARY: summary };
  const result = await run(process.execPath, [path.join(scripts, 'production-runner-health.mjs')], { env });
  const contents = await readFile(summary, 'utf8');
  assert.doesNotMatch(result.stdout + result.stderr + contents, /test-secret|test-actions-token|test-runner-token/);
  return { ...result, evidence: JSON.parse(result.stdout), summary: contents,
    calls: (await readFile(calls, 'utf8')).trim().split('\n').map(line => JSON.parse(line)) };
}

for (const [status, category] of [[401, 'authentication_failed'], [403, 'permission_denied'], [404, 'not_found'], [429, 'rate_limited'], [503, 'server_error']]) {
  test(`runner API ${status} retains safe failure evidence and fails stale monitoring`, async t => {
    const r = await runnerApiFixture(t, { status });
    assert.equal(r.code, 1, r.stderr);
    assert.equal(r.evidence.classification, 'unknown');
    assert.equal(r.evidence.reason, 'stale_heartbeat_runner_status_unavailable');
    assert.deepEqual(r.evidence.api_errors.runners, { category, http_status: status });
    assert.equal(r.evidence.runner_status_available, false);
    assert.equal(r.evidence.service_health, 'not_checked');
    assert.ok(r.evidence.latest_age_minutes > 75);
    assert.match(r.summary, new RegExp(category));
  });
}

for (const [name, options] of [
  ['primary limit with exhausted remaining header', { headers: ['x-ratelimit-remaining: 0'] }],
  ['secondary limit with Retry-After and remaining budget', { headers: ['X-RateLimit-Remaining: 32', 'Retry-After: 60'] }],
  ['secondary limit message without Retry-After', { message: 'You have exceeded a secondary rate limit. test-secret-in-API-body' }],
]) {
  test(`runner API 403 rate limit: ${name}`, async t => {
    const r = await runnerApiFixture(t, { status: 403, ...options });
    assert.equal(r.code, 1, r.stderr);
    assert.equal(r.evidence.classification, 'unknown');
    assert.deepEqual(r.evidence.api_errors.runners, { category: 'rate_limited', http_status: 403 });
    assert.match(r.summary, /rate_limited/);
  });
}

test('dedicated read token is used only for runner status, and online evidence explains stale scheduling', async t => {
  const r = await runnerApiFixture(t);
  assert.equal(r.code, 0, r.stderr);
  assert.equal(r.evidence.classification, 'scheduling_delay');
  assert.equal(r.evidence.service_health, 'not_checked');
  assert.deepEqual(r.evidence.api_errors, { runs: null, jobs: null, runners: null });
  assert.deepEqual(r.calls, [{ kind: 'runs', actionsToken: true, runnerToken: false },
    { kind: 'jobs', actionsToken: true, runnerToken: false }, { kind: 'runners', actionsToken: false, runnerToken: true }]);
});

test('runner API keeps the default identity when no dedicated token is configured', async t => {
  const r = await runnerApiFixture(t, { dedicatedToken: false });
  assert.equal(r.code, 0, r.stderr);
  assert.ok(r.calls.every(call => call.actionsToken && !call.runnerToken));
});

test('direct offline status still fails when a dedicated read token is used', async t => {
  const r = await runnerApiFixture(t, { runnerStatus: 'offline' });
  assert.equal(r.code, 1, r.stderr);
  assert.equal(r.evidence.classification, 'offline');
});

test('invalid runner API JSON remains unknown without exposing response content', async t => {
  const r = await runnerApiFixture(t, { invalidResponse: true });
  assert.equal(r.code, 1, r.stderr);
  assert.deepEqual(r.evidence.api_errors.runners, { category: 'invalid_response', http_status: 200 });
});

test('runner API timeout is bounded and distinct from permission denial', async t => {
  const r = await runnerApiFixture(t, { timeout: true });
  assert.equal(r.code, 1, r.stderr);
  assert.deepEqual(r.evidence.api_errors.runners, { category: 'timeout', http_status: null });
});

for (const failedEndpoint of ['runs', 'jobs']) {
  test(`${failedEndpoint} API failure is visible even when runner status is readable`, async t => {
    const r = await runnerApiFixture(t, { failedEndpoint, status: 503 });
    assert.equal(r.code, 1, r.stderr);
    assert.equal(r.evidence.classification, 'unknown');
    assert.deepEqual(r.evidence.api_errors[failedEndpoint], { category: 'server_error', http_status: 503 });
  });
}

test('SQLite read-only preserves stopped WAL, special paths, errors and write rejection', async t => {
  const dir = await temp(t), db = path.join(dir, 'db ?#% space.db');
  const python = spawn('python3', ['-c', `import sqlite3,sys,time\nc=sqlite3.connect(sys.argv[1]);c.execute('PRAGMA journal_mode=WAL');c.execute('PRAGMA wal_autocheckpoint=0');c.execute('CREATE TABLE facts(value)');c.execute('INSERT INTO facts VALUES(42)');c.commit();print('ready',flush=True);time.sleep(60)`, db], { stdio: ['ignore', 'pipe', 'pipe'] });
  const ended = new Promise(resolve => python.on('close', resolve));
  t.after(() => { if (python.exitCode === null) python.kill('SIGKILL'); });
  await new Promise((resolve, reject) => { python.stdout.once('data', resolve); python.once('error', reject); });
  python.kill('SIGKILL'); await ended;
  const original = await readFile(db), wal = await readFile(db + '-wal'); assert.ok(wal.length > 0);
  const query = sql => run('bash', [path.join(scripts, 'sqlite-readonly.sh'), db, sql]);
  let r = await query('SELECT value FROM facts;'); assert.equal(r.code, 0, r.stderr); assert.equal(r.stdout.trim(), '42');
  r = await query('INSERT INTO facts VALUES(99);'); assert.notEqual(r.code, 0); assert.match(r.stderr, /readonly/i);
  assert.deepEqual(await readFile(db), original); assert.deepEqual(await readFile(db + '-wal'), wal);
  const missing = path.join(dir, 'missing.db');
  r = await run('bash', [path.join(scripts, 'sqlite-readonly.sh'), missing, 'SELECT 1;']); assert.notEqual(r.code, 0); assert.equal(existsSync(missing), false);
  const broken = path.join(dir, 'broken.db'); await writeFile(broken, 'not a database');
  r = await run('bash', [path.join(scripts, 'sqlite-readonly.sh'), broken, 'PRAGMA integrity_check;']); assert.notEqual(r.code, 0);
  if (process.getuid?.() !== 0) {
    await chmod(db, 0); r = await query('SELECT value FROM facts;'); await chmod(db, 0o600); assert.notEqual(r.code, 0);
  } else t.diagnostic('Permission case unavailable under root; run this test as an unprivileged user.');
});
async function backupFixture(t) {
  const dir = await temp(t), db = path.join(dir, 'input.db'), backups = path.join(dir, 'backups');
  const tables = ['podcasts', 'episodes', 'tags', 'podcasts_tags', 'workflows', 'jobs', 'job_executions', 'reports', 'sync_configs'];
  const schema = tables.map(n => `CREATE TABLE ${n}(id INTEGER);`).join('') + 'CREATE TABLE schema_migrations(version INTEGER);INSERT INTO schema_migrations VALUES(32);';
  const r = await run('sqlite3', [db, schema]); assert.equal(r.code, 0, r.stderr);
  return { dir, db, backups, env: { ...process.env, DB_PATH: db, BACKUP_DIR: backups, COMPRESS: 'false', KEEP: '2' } };
}
test('backup exposes verified completion and never starts a backup from status query', async t => {
  const f = await backupFixture(t);
  let r = await run('bash', [path.join(scripts, 'backup-db.sh')], { env: f.env }); assert.equal(r.code, 0, r.stderr);
  const artifact = path.join(f.backups, (await readdir(f.backups)).find(n => n.endsWith('.db')));
  const before = await readdir(f.backups);
  r = await run('bash', [path.join(scripts, 'backup-db.sh'), '--status', artifact], { env: f.env }); assert.equal(r.code, 0, r.stderr); assert.match(r.stdout, /state=completed/);
  assert.deepEqual(await readdir(f.backups), before);
  await writeFile(artifact, 'corruption');
  r = await run('bash', [path.join(scripts, 'backup-db.sh'), '--status', artifact], { env: f.env }); assert.notEqual(r.code, 0); assert.match(r.stdout, /state=unknown/);
});
test('slow backup remains queryable and compressor failure is not completion', async t => {
  const f = await backupFixture(t), bin = path.join(f.dir, 'bin'), marker = path.join(f.dir, 'continue'); await mkdir(bin);
  await writeFile(path.join(bin, 'gzip'), `#!/bin/bash\nwhile [ ! -f '${marker}' ]; do sleep 0.1; done\nexit 9\n`, { mode: 0o755 });
  const env = { ...f.env, COMPRESS: 'true', PATH: bin + ':' + process.env.PATH };
  const child = spawn('bash', [path.join(scripts, 'backup-db.sh')], { env, stdio: ['ignore', 'ignore', 'pipe'] });
  const ended = new Promise(resolve => child.on('close', resolve)); t.after(() => { if (child.exitCode === null) child.kill(); });
  let status;
  await until(async () => { const files = await readdir(f.backups).catch(() => []); status = files.find(n => n.endsWith('.status')); return status && (await readFile(path.join(f.backups, status), 'utf8')).includes('phase=compressing'); });
  const artifact = path.join(f.backups, status.replace(/\.status$/, ''));
  let r = await run('bash', [path.join(scripts, 'backup-db.sh'), '--status', artifact], { env }); assert.equal(r.code, 0); assert.match(r.stdout, /state=running/);
  assert.equal((await readdir(f.backups)).filter(n => n.endsWith('.status')).length, 1);
  await writeFile(marker, ''); assert.equal(await ended, 9);
  r = await run('bash', [path.join(scripts, 'backup-db.sh'), '--status', artifact], { env }); assert.notEqual(r.code, 0); assert.match(r.stdout, /state=failed/); assert.equal(existsSync(artifact + '.meta'), false);
});

test('diagnostic artifact contains only allowed facts even with secrets and oversized logs', async t => {
  const dir = await temp(t), output = path.join(dir, 'diagnostics'); await mkdir(path.join(dir, 'logs'));
  const secret = 'SECRET_AUTH_TOKEN_private_body_signed_url';
  await writeFile(path.join(dir, 'logs/backend.log'), 'x'.repeat(100000) + '\nEADDRINUSE ' + secret);
  const curl = path.join(dir, 'curl');
  await writeFile(curl, `#!/bin/bash\nprintf '%s' '{"status":"ok","release_id":"${secret}","body":"${secret}"}'\n`, { mode: 0o755 });
  const r = await run(process.execPath, [path.join(scripts, 'release-diagnostics.mjs'), 'start', 'failed'], { env: { ...process.env, MAGICPODCAST_PROJECT_DIR: dir, MAGICPODCAST_DIAGNOSTICS_DIR: output, MAGICPODCAST_CURL_BIN: curl } });
  assert.equal(r.code, 0, r.stderr);
  const text = await readFile(path.join(output, (await readdir(output))[0]), 'utf8');
  assert.equal(text.includes(secret), false); assert.ok(text.length < 8192);
  const report = JSON.parse(text); assert.equal(report.actual_release, null); assert.deepEqual(report.logs.backend.error_classes, ['address_in_use']); assert.equal(report.logs.backend.truncated, true); assert.equal(report.logs.frontend.available, false);
});
test('diagnostic hanging probe is bounded and produces a timeout fact', async t => {
  const dir = await temp(t), output = path.join(dir, 'diagnostics'), curl = path.join(dir, 'curl');
  await writeFile(curl, '#!/bin/bash\nexec sleep 20\n', { mode: 0o755 });
  const start = Date.now();
  const r = await run(process.execPath, [path.join(scripts, 'release-diagnostics.mjs'), 'health', 'failed'], { env: { ...process.env, MAGICPODCAST_PROJECT_DIR: dir, MAGICPODCAST_DIAGNOSTICS_DIR: output, MAGICPODCAST_CURL_BIN: curl } });
  assert.equal(r.code, 0, r.stderr); assert.ok(Date.now() - start < 10000);
  const report = JSON.parse(await readFile(path.join(output, (await readdir(output))[0]), 'utf8')); assert.equal(report.health.timed_out, true);
});

test('compressed backups require complete metadata and keep the existing count policy', async t => {
  const f = await backupFixture(t), bin = path.join(f.dir, 'bin'); await mkdir(bin);
  const date = (await run('which', ['date'])).stdout.trim();
  await writeFile(path.join(bin, 'date'), `#!/bin/bash\nif [ "$1" = '+%Y%m%d_%H%M%S' ]; then printf '%s\\n' "$FIXTURE_TIMESTAMP"; else exec '${date}' "$@"; fi\n`, { mode: 0o755 });
  for (const time of ['20260913_010001', '20260913_010002', '20260913_010003']) {
    const r = await run('bash', [path.join(scripts, 'backup-db.sh')], { env: { ...f.env, COMPRESS: 'true', FIXTURE_TIMESTAMP: time, PATH: bin + ':' + process.env.PATH } });
    assert.equal(r.code, 0, r.stderr);
  }
  const files = await readdir(f.backups);
  assert.equal(files.filter(n => n.endsWith('.db.gz')).length, 2);
  assert.equal(files.some(n => n.includes('010001')), false);
  const artifact = path.join(f.backups, files.find(n => n.endsWith('.db.gz')));
  let r = await run('bash', [path.join(scripts, 'backup-db.sh'), '--status', artifact]); assert.equal(r.code, 0, r.stderr);
  await rm(artifact + '.meta');
  r = await run('bash', [path.join(scripts, 'backup-db.sh'), '--status', artifact]); assert.notEqual(r.code, 0); assert.match(r.stdout, /state=unknown/);
});

test('lost backup owner is unknown rather than success or automatic retry', async t => {
  const f = await backupFixture(t), bin = path.join(f.dir, 'bin'); await mkdir(bin);
  await writeFile(path.join(bin, 'gzip'), '#!/bin/bash\nexec sleep 60\n', { mode: 0o755 });
  const child = spawn('bash', [path.join(scripts, 'backup-db.sh')], {
    detached: true, stdio: 'ignore', env: { ...f.env, COMPRESS: 'true', PATH: bin + ':' + process.env.PATH },
  });
  const ended = new Promise(resolve => child.on('close', resolve));
  t.after(() => { try { process.kill(-child.pid, 'SIGKILL'); } catch {} });
  let status;
  await until(async () => { const files = await readdir(f.backups).catch(() => []); status = files.find(n => n.endsWith('.status')); return status && (await readFile(path.join(f.backups, status), 'utf8')).includes('phase=compressing'); });
  child.kill('SIGKILL'); await ended;
  const before = await readdir(f.backups);
  const r = await run('bash', [path.join(scripts, 'backup-db.sh'), '--status', path.join(f.backups, status.replace(/\.status$/, ''))]);
  assert.notEqual(r.code, 0); assert.match(r.stdout, /state=unknown/); assert.doesNotMatch(r.stdout, /state=completed/);
  assert.deepEqual(await readdir(f.backups), before);
});

test('diagnostic deadline kills a probe that ignores SIGTERM', async t => {
  const dir = await temp(t), output = path.join(dir, 'diagnostics'), curl = path.join(dir, 'curl');
  await writeFile(curl, `#!/bin/bash\nexec '${process.execPath}' -e 'process.on("SIGTERM",()=>{});setTimeout(()=>process.exit(0),12000)'\n`, { mode: 0o755 });
  const start = Date.now();
  const r = await run(process.execPath, [path.join(scripts, 'release-diagnostics.mjs'), 'health', 'failed'], {
    env: { ...process.env, MAGICPODCAST_PROJECT_DIR: dir, MAGICPODCAST_DIAGNOSTICS_DIR: output, MAGICPODCAST_CURL_BIN: curl },
  });
  assert.equal(r.code, 0, r.stderr); assert.ok(Date.now() - start < 7500, 'ignored SIGTERM delayed recovery');
  const report = JSON.parse(await readFile(path.join(output, (await readdir(output))[0]), 'utf8')); assert.equal(report.health.timed_out, true);
});

test('readiness diagnostic records the failed schema check instead of healthy liveness', async t => {
  const dir = await temp(t), output = path.join(dir, 'diagnostics'), curl = path.join(dir, 'curl');
  await writeFile(curl, `#!/bin/bash\nfor arg in "$@"; do [ "$arg" != --fail ] || exit 22; done\ncase "\${@: -1}" in\n */ready) printf '%s\\n503' '{"status":"error","schema_version":31}' ;;\n *) printf '%s' '{"status":"ok"}' ;;\nesac\n`, { mode: 0o755 });
  const r = await run(process.execPath, [path.join(scripts, 'release-diagnostics.mjs'), 'readiness', 'failed'], {
    env: { ...process.env, MAGICPODCAST_PROJECT_DIR: dir, MAGICPODCAST_DIAGNOSTICS_DIR: output, MAGICPODCAST_CURL_BIN: curl, MAGICPODCAST_RELEASE_SCHEMA_VERSION_OVERRIDE: '32' },
  });
  assert.equal(r.code, 0, r.stderr);
  const report = JSON.parse(await readFile(path.join(output, (await readdir(output))[0]), 'utf8'));
  assert.equal(report.health.status_ok, false); assert.equal(report.health.http_status, 503); assert.equal(report.health.schema_matches, false); assert.equal(report.health.actual_schema, 31);
});

test('managed outer health diagnosis compares against its actual release root', async t => {
  const dir = await temp(t), releaseRoot = path.join(dir, 'custom-releases'), output = path.join(dir, 'diagnostics'), curl = path.join(dir, 'curl');
  await mkdir(releaseRoot);
  await writeFile(path.join(releaseRoot, 'current.env'), 'release_id=20260913T010000Z-abcdef0-123\nfrontend_build_id=expected\n');
  await writeFile(curl, `#!/bin/bash\nprintf '%s' '{"status":"ok","release_id":"20260913T010000Z-abcdef0-123","frontend_build_id":"wrong"}'\n`, { mode: 0o755 });
  const r = await run(process.execPath, [path.join(scripts, 'release-diagnostics.mjs'), 'health', 'failed'], {
    env: { ...process.env, MAGICPODCAST_PROJECT_DIR: dir, MAGICPODCAST_RELEASE_ROOT: releaseRoot, MAGICPODCAST_DIAGNOSTICS_DIR: output, MAGICPODCAST_CURL_BIN: curl },
  });
  assert.equal(r.code, 0, r.stderr);
  const report = JSON.parse(await readFile(path.join(output, (await readdir(output))[0]), 'utf8'));
  assert.equal(report.health.release_matches, true); assert.equal(report.health.frontend_matches, false);
});

test('diagnostic unreachable service leaves version and profile comparisons unknown', async t => {
  const dir = await temp(t), output = path.join(dir, 'diagnostics'), curl = path.join(dir, 'curl');
  await writeFile(curl, '#!/bin/bash\nexit 7\n', { mode: 0o755 });
  const r = await run(process.execPath, [path.join(scripts, 'release-diagnostics.mjs'), 'health', 'failed'], {
    env: { ...process.env, MAGICPODCAST_PROJECT_DIR: dir, MAGICPODCAST_DIAGNOSTICS_DIR: output, MAGICPODCAST_CURL_BIN: curl, MAGICPODCAST_DIAGNOSTIC_RELEASE: '20260913T010000Z-abcdef0-123' },
  });
  assert.equal(r.code, 0, r.stderr);
  const report = JSON.parse(await readFile(path.join(output, (await readdir(output))[0]), 'utf8'));
  assert.equal(report.health.reachable, false);
  for (const key of ['release_matches', 'frontend_matches', 'production_profile', 'schema_matches', 'status_ok']) assert.equal(report.health[key], null);
});
