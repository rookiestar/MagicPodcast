// Run from repo root with node --test scripts/patrol-rehearsal.mjs. Loopback only.
import assert from 'node:assert/strict';
import { spawn, execFile } from 'node:child_process';
import { once } from 'node:events';
import { mkdtemp, writeFile, rm, readFile } from 'node:fs/promises';
import { createServer } from 'node:net';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import { createInterface } from 'node:readline';
import { promisify } from 'node:util';
import { setTimeout as sleep } from 'node:timers/promises';
import test from 'node:test';
import { recordContinuity } from './record-release-continuity.mjs';
import { releaseTargetFile, switchReleasePair } from './switch-release-pair.mjs';
import { promotePair } from './rolling-production.mjs';
import { observe } from './observe-production-release.mjs';

const exec = promisify(execFile);
const url = (port) => 'http://127.0.0.1:' + port;
const asset = (id) => '/__magicpodcast/releases/' + id + '/_next/static/page.js';

function stats(report) {
  return Object.fromEntries(
    [...new Set(report.samples.map((s) => s.route))].map((route) => {
      const list = report.samples
        .filter((s) => s.route === route)
        .map((s) => s.elapsedMs)
        .sort((a, b) => a - b);
      return [route, { count: list.length, p95: list[Math.ceil(0.95 * list.length) - 1], max: list.at(-1) }];
    }),
  );
}

test('patrol overlap through both isolated ingress listeners', { timeout: 400_000 }, async (t) => {
  const days = Number(process.env.PATROL_OUTAGE_DAYS || 0);
  assert.ok([0, 30, 90].includes(days));
  console.log('outage days', days);
  const root = await mkdtemp(join(tmpdir(), 'patrol-fixture-'));
  t.after(() => rm(root, { recursive: true, force: true }));
  const server = join(root, 'fixture');
  const binary = join(root, 'proxy');
  await exec('go', ['-C', 'backend', 'test', '-tags=patrolrehearsal', '-c', '-o', server, './internal/handlers']);
  await exec('go', ['-C', 'backend', 'build', '-o', binary, './cmd/release-proxy']);
  const children = [];
  function start(cmd, args, env) {
    const child = spawn(cmd, args, {
      cwd: root,
      env: { PATH: process.env.PATH, HOME: root, TMPDIR: root, ...env },
      stdio: ['ignore', 'pipe', 'inherit'],
    });
    children.push(child);
    return child;
  }
  t.after(async () => {
    await Promise.all(
      children.map(async (child) => {
        if (child.exitCode !== null || child.signalCode !== null) return;
        const stopped = once(child, 'exit');
        child.kill('SIGTERM');
        await stopped;
      }),
    );
  });
  const idle = [];
  for (let i = 0; i < 7; i++) {
    const listener = createServer().listen(0, '127.0.0.1');
    await once(listener, 'listening');
    idle.push(listener);
  }
  const [left, right, web, api, status, frontA, frontB] = idle.map((item) => item.address().port);
  await Promise.all(idle.map((item) => new Promise((resolve) => item.close(resolve))));
  async function fixture(name, frontendPort) {
    const releaseId = '20261226T08000' + name + 'Z-abcdef12-' + name;
    const marker = join(root, releaseId);
    const child = start(server, ['-test.run=^TestPatrolContinuityFixture$', '-test.timeout=320s'], {
      PATROL_FIXTURE_RELEASE: releaseId,
      PATROL_OUTAGE_DAYS: String(days),
      PATROL_FIXTURE_MARKER: marker,
    });
    const lines = createInterface({ input: child.stdout });
    for await (const line of lines) {
      if (!line.startsWith('FIXTURE ')) {
        if (line.includes('patrol ') || line.includes('Error:')) console.log(line);
        continue;
      }
      const backendPort = Number(line.split(':').at(-1));
      const ready = await (await fetch(url(backendPort) + '/ready')).json();
      assert.equal(ready.release_id, releaseId);
      lines.on('line', (line) => {
        if (
          line.includes('patrol run=') ||
          line.includes('stage=write') ||
          line.includes('stage=cycles workflow=11 ') ||
          line.includes('stage=workflow workflow=1 ')
        )
          console.log(line);
      });
      const { stdout } = await exec('ps', ['-p', String(child.pid), '-o', 'lstart=']);
      return {
        child,
        marker,
        startedAt: stdout.trim(),
        pair: {
          releaseId,
          frontendPort,
          backendPort,
          frontendBuildId: ready.frontend_build_id,
          schemaVersion: ready.schema_version,
        },
      };
    }
    throw Error('fixture failed to start');
  }
  const old = await fixture(1, frontA);
  const next = await fixture(2, frontB);
  let lease;
  async function transfer(from, to) {
    assert.equal(lease, from);
    if (from) await rm(from.marker + '.owner', { force: true });
    lease = undefined;
    await writeFile(to.marker + '.owner', String(to.child.pid));
    lease = to;
  }
  const settle = async (f) => {
    assert.equal(lease, f);
    await writeFile(f.marker + '.stable', String(f.child.pid));
  };
  const rejectStandby = async (f) => {
    const res = await fetch(url(f.pair.backendPort) + '/api/v1/workflows/patrol/run', { method: 'POST' });
    assert.equal(res.status, 409);
    assert.match(await res.text(), /PATROL_BUSY/);
  };
  await transfer(undefined, old);
  await settle(old);
  await rejectStandby(next);
  const file = join(root, 'targets.json');
  await writeFile(file, releaseTargetFile(old.pair));
  start(binary, [
    '-targets',
    file,
    '-frontend-port',
    String(web),
    '-backend-port',
    String(api),
    '-status-port',
    String(status),
  ]).stdout.resume();
  const conf = join(root, 'nginx.conf');
  const forward = (port) => 'proxy_pass http://127.0.0.1:' + port + ';';
  await writeFile(
    conf,
    [
      'pid ' + root + '/nginx.pid; error_log ' + root + '/error.log; events { worker_connections 128; }',
      'http { access_log off;',
      ...[old, next].map(
        ({ pair }) =>
          'server { listen 127.0.0.1:' +
          pair.frontendPort +
          '; location / { ' +
          forward(pair.backendPort) +
          ' } }',
      ),
      ...[left, right].map(
        (port) =>
          'server { listen 127.0.0.1:' +
          port +
          '; location /api/v1/ { ' +
          forward(api) +
          ' } location / { proxy_set_header Host frontend; ' +
          forward(web) +
          ' } }',
      ),
      '}',
    ].join('\n'),
  );
  start('nginx', ['-p', root, '-c', conf, '-g', 'daemon off;']).stdout.resume();
  for (let i = 0; i < 50; i++) {
    try {
      if ((await fetch(url(left) + '/ready')).ok) break;
    } catch {
      /* startup */
    }
    await sleep(50);
  }
  async function control(f, route) {
    const res = await fetch(url(f.pair.backendPort) + route, {
      method: 'POST',
      signal: AbortSignal.timeout(18000),
    });
    const body = await res.text();
    assert.equal(res.status, 200, body);
    return body;
  }
  const action = async (f, mode) => assert.equal(await control(f, '/start/' + mode), 'paused');
  const resume = async (f) => JSON.parse(await control(f, '/resume'));
  const probe = async (label, transition, target, healthy = true) => {
    const report = await recordContinuity(url(left), join(root, label + '.json'), transition, {
      extraOrigins: [url(right)],
      requireHealthyStart: true,
      target: target.pair.releaseId,
    });
    console.log(
      label,
      JSON.stringify({ requests: report.requests, failed: report.failedRequests, routes: stats(report) }),
    );
    if (healthy) {
      assert.equal(report.deploymentExit, 0);
      assert.equal(report.failedRequests, 0, JSON.stringify(report.failures.slice(0, 2)));
      for (const ingress of [left, right]) {
        assert.ok(
          report.samples.some(
            (item) =>
              item.origin === url(ingress) &&
              item.route === '/ready' &&
              item.observed === target.pair.releaseId,
          ),
        );
      }
      assert.ok(report.samples.every((x) => x.ok && x.elapsedMs < 2000));
      assert.equal(report.samples.filter((x) => x.phase === 'asset').length, 2);
    }
    return report;
  };
  let controlResult;
  const previous = await probe(
    'control',
    async () => {
      await action(old, 'legacy');
      await sleep(61050);
      const baseline = await resume(old);
      assert.ok(baseline.pause_ms >= 61000);
      controlResult = baseline;
      console.log('legacy', baseline);
      return 0;
    },
    old,
    false,
  );
  assert.ok(previous.failures.some((f) => f.error === 'TimeoutError'));
  const swap = async (a, b) =>
    switchReleasePair({
      previous: a.pair,
      candidate: b.pair,
      profile: 'fixture',
      targetFile: file,
      ingressPort: left,
    });
  // 显式核对候选接管失败与实际接流，原始失败和恢复复测分开。
  const failedFile = join(root, 'failed.json');
  await assert.rejects(
    recordContinuity(
      url(left),
      failedFile,
      async () => {
        let retired = false;
        await promotePair(old, next, {
          publish: async (_, __, retiring) => {
            if (retiring) await swap(old, next);
          },
          verify: async (pair) =>
            assert.equal((await (await fetch(url(left) + '/ready')).json()).release_id, pair.pair.releaseId),
          drain: async () => {},
          retire: async () => {
            retired = true;
          },
          activate: async () => {
            assert.ok(retired);
            await transfer(old, next);
            await rejectStandby(next);
            throw Error('owner verification timed out');
          },
          rollback: async () => assert.fail('retired version cannot receive traffic'),
          abandon: async () => assert.fail('must preserve the serving pair for recovery'),
        });
      },
      { extraOrigins: [url(right)], target: next.pair.releaseId, phase: () => 'ownership' },
    ),
    /owner verification timed out/,
  );
  const failure = JSON.parse(await readFile(failedFile, 'utf8'));
  assert.equal(failure.deploymentExit, 1);
  assert.ok(failure.samples.some((x) => x.observed === next.pair.releaseId));
  const recovered = await probe('recheck', async () => 0, next);
  assert.ok(recovered.startedAt >= failure.finishedAt);
  assert.equal(JSON.parse(await readFile(failedFile, 'utf8')).deploymentExit, 1);
  await settle(next);
  await swap(next, old);
  await transfer(next, old);
  await settle(old);
  await rm(next.marker + '.stable');
  const slow = await probe(
    'deploy',
    async () => {
      await swap(old, next);
      await transfer(old, next);
      await rejectStandby(next);
      await settle(next);
      await rejectStandby(old);
      await action(next, 'daily');
      const busy = await fetch(url(next.pair.backendPort) + '/api/v1/workflows/patrol/run', { method: 'POST' });
      assert.equal(busy.status, 409);
      assert.match(await busy.text(), /PATROL_BUSY/);
      const begin = performance.now();
      await sleep(61050);
      const result = await resume(next);
      console.log('daily', result);
      assert.ok(result.pause_ms >= 61000 && result.runs === 1);
      assert.equal(result.findings, controlResult.findings);
      assert.equal(result.overlaps, 1);
      // The synthetic schedule is ten minutes past its last due slot.
      assert.equal(result.findings - 39, days * 24);
      assert.equal(result.recoveries, controlResult.recoveries);
      assert.equal(result.pending, false);
      assert.ok(performance.now() - begin >= 61000);
      return 0;
    },
    next,
  );
  assert.ok(slow.rounds >= 50);
  assert.equal(await control(next, '/start/daily'), 'skipped');
  const run = { runId: '778', runAttempt: '1' };
  const baseline = {
    ...run,
    releaseId: next.pair.releaseId,
    frontendBuildId: next.pair.frontendBuildId,
    pid: String(next.child.pid),
    startedAt: next.startedAt,
    sha: 'abcdef12'.padEnd(40, '0'),
  };
  const result = await observe(baseline, run, {
    fixture: true,
    readProcess: async () => {
      const { stdout } = await exec('ps', ['-p', baseline.pid, '-o', 'lstart=']);
      return { pid: baseline.pid, startedAt: stdout.trim() };
    },
    get: async (path, format) => {
      const route = new URL(path);
      const port = route.port === '8080' ? next.pair.backendPort : left;
      const res = await fetch(url(port) + route.pathname, { signal: AbortSignal.timeout(2000) });
      assert.equal(res.status, 200);
      return format === 'text' ? res.text() : res.json();
    },
  });
  assert.deepEqual(result.failures, []);
  assert.equal(result.passed, 44);
  console.log('post-deploy observation', result);
  for (const mode of ['manual', 'tomorrow']) {
    await probe(
      mode,
      async () => {
        await action(next, mode);
        await sleep(2200);
        const result = await resume(next);
        assert.equal(result.runs, mode === 'manual' ? 2 : 3);
        assert.equal(result.overlaps, result.runs);
        console.log(mode, result);
        return 0;
      },
      next,
    );
  }
  await probe(
    'rollback',
    async () => {
      await swap(next, old);
      await transfer(next, old);
      await settle(old);
      await rejectStandby(next);
      assert.equal(await control(old, '/start/daily'), 'skipped');
      return 0;
    },
    old,
  );
  assert.equal(await (await fetch(url(right) + asset(next.pair.releaseId))).text(), next.pair.releaseId);
  assert.equal(JSON.parse(await readFile(file, 'utf8')).backendPort, old.pair.backendPort);
});
