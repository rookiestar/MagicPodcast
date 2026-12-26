import assert from 'node:assert/strict';
import { once } from 'node:events';
import { execFile, spawn } from 'node:child_process';
import { createServer } from 'node:http';
import { mkdir, mkdtemp, readFile, rm, symlink, writeFile } from 'node:fs/promises';
import { join } from 'node:path';
import { tmpdir } from 'node:os';
import { setTimeout as sleep } from 'node:timers/promises';
import test from 'node:test';
import { fileURLToPath } from 'node:url';
import { promisify } from 'node:util';
import { recordContinuity } from '../record-release-continuity.mjs';
import { retainReleaseAssets } from '../retain-release-assets.mjs';
import { releaseTargetFile, switchReleasePair } from '../switch-release-pair.mjs';
import { prepareFrontend, processStillOwnsWork, promotePair, withCandidate } from '../rolling-production.mjs';

const exec = promisify(execFile);
const url = (port, route) => `http://127.0.0.1:${port}${route}`;
const assetFor = release => `/__magicpodcast/releases/${release}/_next/static/page.js`;

test('production promotes only after incumbent requests and workflows have drained', async () => {
  const events = [];
  const api = Object.fromEntries(['publish', 'verify', 'drain', 'retire', 'activate', 'rollback', 'abandon']
    .map(name => [name, async pair => events.push(`${name} ${pair}`)]));
  await promotePair('old', 'new', api);
  assert.deepEqual(events, ['publish new', 'verify new', 'drain old', 'retire old', 'activate new', 'verify new', 'publish new']);

  events.length = 0;
  await assert.rejects(promotePair('old', 'new', {
    ...api, drain: async () => { throw new Error('Stream still active'); },
  }), /Stream still active/);
  assert.deepEqual(events, ['publish new', 'verify new', 'rollback old', 'verify old', 'abandon new']);

  events.length = 0;
  await assert.rejects(promotePair('old', 'new', {
    ...api, retire: async () => { throw new Error('Retirement incomplete'); },
  }), /Retirement incomplete/);
  assert.deepEqual(events, ['publish new', 'verify new', 'drain old']);
});

test('only a surviving incumbent can still finish its workflows', async () => {
  const pair = { processes: { backend: { pid: 100, identity: 'old start time' } } };
  assert.equal(await processStillOwnsWork(pair, async () => 'old start time'), true);
  assert.equal(await processStillOwnsWork(pair, async () => null), false);
  assert.equal(await processStillOwnsWork(pair, async () => 'reused PID'), false);
});

test('a failed first ingress setup reclaims the warmed slot without stopping published traffic', async () => {
  const candidate = { releaseId: 'new' };
  const cleanup = [];
  const deps = {
    warm: async () => {},
    state: async () => ({ releaseId: 'old' }),
    cleanup: async pair => cleanup.push(pair.releaseId),
  };
  const failedSetup = async () => { throw new Error('Ingress setup failed'); };
  await assert.rejects(withCandidate(candidate, failedSetup, deps), /Ingress setup failed/);
  assert.deepEqual(cleanup, ['new']);
  await assert.rejects(withCandidate(candidate, failedSetup, { ...deps, state: async () => candidate }), /Ingress setup failed/);
  assert.deepEqual(cleanup, ['new']);
});

async function temp(t) {
  const root = await mkdtemp(join(tmpdir(), 'release-switch-'));
  t.after(() => rm(root, { force: true, recursive: true }));
  return root;
}

test('an external module can be loaded from the relocated server bundle', async t => {
  const root = await temp(t);
  const frontend = join(root, 'frontend');
  const stage = join(root, 'release');
  const bundle = join(stage, 'frontend.next/server/entry.cjs');
  await mkdir(join(frontend, 'public'), { recursive: true });
  await mkdir(join(frontend, 'node_modules/fixture-dependency'), { recursive: true });
  await mkdir(join(stage, 'frontend.next/server'), { recursive: true });
  await writeFile(join(frontend, 'next.config.js'), 'module.exports = {};');
  await writeFile(join(frontend, 'package.json'), '{}');
  await writeFile(join(frontend, 'node_modules/fixture-dependency/index.js'), 'module.exports = "from-runtime";');
  await writeFile(bundle, 'console.log(require("fixture-dependency"));');

  const web = await prepareFrontend({}, { stage, frontend });
  const result = await exec(process.execPath, [join(web, '.next/server/entry.cjs')]);
  assert.equal(result.stdout.trim(), 'from-runtime');
});

async function listen(t, handler) {
  const server = createServer(handler);
  server.listen(0, '127.0.0.1');
  await once(server, 'listening');
  t.after(() => { server.close(); server.closeAllConnections(); });
  return server;
}

function ready(pair) {
  return { status: 'ok', database: 'ok', release_id: pair.releaseId, frontend_build_id: pair.frontendBuildId,
    schema_version: pair.schemaVersion, data_profile: 'fixture' };
}

test('publishes immutable static files atomically and rejects symlinks and path traversal', async t => {
  const root = await temp(t);
  const built = join(root, 'build');
  await mkdir(join(built, 'static'), { recursive: true });
  await writeFile(join(built, 'static/page.js'), 'first');
  const store = join(root, 'asset-store');
  await Promise.all([retainReleaseAssets(store, 'release-a', built), retainReleaseAssets(store, 'release-a', built)]);
  const saved = join(store, 'release-a', '_next/static/page.js');
  assert.equal(await readFile(saved, 'utf8'), 'first');
  await writeFile(join(built, 'static/page.js'), 'changed');
  await retainReleaseAssets(store, 'release-a', built);
  assert.equal(await readFile(saved, 'utf8'), 'first');
  await assert.rejects(retainReleaseAssets(store, '../invalid', built), /Invalid release ID/);
  await symlink('/dev/null', join(built, 'static/link.js'));
  await assert.rejects(retainReleaseAssets(store, 'release-b', built), /only files and directories/);
  await assert.rejects(readFile(join(store, 'release-b/_next/static/page.js')), { code: 'ENOENT' });
});

test('samples before, during and after deployment, records 502 and returns the original deployment status', async t => {
  const root = await temp(t);
  let checks = 0;
  const fixture = await listen(t, (req, res) => {
    if (req.url === '/ready') {
      checks++;
      res.statusCode = checks === 2 ? 502 : 200;
      return res.end(JSON.stringify({ status: 'ok' }));
    }
    if (req.url === '/discovery') return res.end(`<script src="${assetFor('old')}"></script>`);
    if (req.url === assetFor('old')) {
      res.statusCode = 404;
      return res.end();
    }
    res.end(JSON.stringify({ success: true, data: { counts: {} } }));
  });
  const reportPath = join(root, 'cutover.json');
  const report = await recordContinuity(url(fixture.address().port, '/'), reportPath, async () => {
    await sleep(160);
    return 7;
  }, { interval: 20 });
  assert.equal(report.deploymentExit, 7);
  assert.equal(report.samples.length,report.requests);
  assert.equal(report.previousAssetChecked, true);
  assert.ok(report.rounds >= 3);
  assert.deepEqual(report.failures.map(item => [item.route, item.status]), [['/ready', 502], [assetFor('old'), 404]]);
  assert.deepEqual(JSON.parse(await readFile(reportPath, 'utf8')), report);
});

test('the deploy launcher reports only probes recorded by the cutover, including when earlier preparation fails', async t => {
  const root = await temp(t);
  const requests = [];
  let phase = 'build';
  const fixture = await listen(t, (req, res) => {
    if (req.url === '/prepared') {
      phase = 'before cutover';
      return res.end();
    }
    if (req.url === '/publish') {
      phase = 'after cutover';
      return res.end();
    }
    requests.push([phase, req.url]);
    if (req.url === '/ready') return res.end(JSON.stringify({ status: 'ok' }));
    if (req.url === '/discovery') {
      return res.end(`<script src="${assetFor(phase === 'before cutover' ? 'old' : 'new')}"></script>`);
    }
    if (req.url === assetFor('old')) return res.end('archived');
    res.end(JSON.stringify({ success: true, data: { counts: {} } }));
  });
  const origin = url(fixture.address().port, '/');
  const reportPath = join(root, 'cutover.json');
  const recorder = new URL('../record-release-continuity.mjs', import.meta.url);
  const command = (source, ...args) => exec(process.execPath, [
    fileURLToPath(recorder), origin, reportPath, '--',
    process.execPath, '--input-type=module', '-e', source, ...args,
  ], { env: {
    ...process.env, MAGICPODCAST_CUTOVER_REPORT: reportPath, MAGICPODCAST_ROLLING_RELEASE: 'true',
    GITHUB_STEP_SUMMARY: '',
  } });

  await assert.rejects(command('process.exitCode = 7'), error => {
    assert.equal(error.code, 7);
    assert.match(error.stdout, /Cutover probes did not run/);
    return true;
  });
  assert.deepEqual(requests, []);
  await assert.rejects(readFile(reportPath), { code: 'ENOENT' });

  const result = await command(`
    import { setTimeout as sleep } from 'node:timers/promises';
    const [module, origin, reportPath] = process.argv.slice(1);
    const { recordContinuity } = await import(module);
    await sleep(1100);
    await fetch(new URL('/prepared', origin));
    await recordContinuity(origin, reportPath, async () => {
      await fetch(new URL('/publish', origin));
      return 0;
    }, { interval: 20, followupMs: 40, requireHealthyStart: true });
  `, recorder.href, origin, reportPath);
  const report = JSON.parse(await readFile(reportPath, 'utf8'));
  assert.equal(report.failedRequests, 0);
  assert.equal(report.requests, requests.length);
  assert.ok(requests.every(([phase]) => phase !== 'build'));
  assert.ok(requests.some(([phase, path]) => phase === 'before cutover' && path === '/ready'));
  assert.ok(requests.some(([phase, path]) => phase === 'after cutover' && path === '/ready'));
  assert.deepEqual(requests.at(-1), ['after cutover', assetFor('old')]);
  assert.match(result.stdout, /Cutover probes: \d+ requests, 0 failures/);
});

async function fixturePair(t, releaseId, directory) {
  const pair = { releaseId, frontendBuildId: `build-${releaseId}`, schemaVersion: 41 };
  let accepting = true;
  let brokenViaProxy = false;
  let openStream;
  const streamStarted = new Promise(resolve => { openStream = resolve; });
  let finishStream;
  const streamFinished = new Promise(resolve => { finishStream = resolve; });
  t.after(() => finishStream());
  const handler = (req, res) => {
    if (req.url === '/ready') {
      res.statusCode = accepting && !(brokenViaProxy && req.headers.host === 'frontend') ? 200 : 503;
      return res.end(JSON.stringify(ready(pair)));
    }
    if (req.url === '/discovery') return res.end(`<script src="${assetFor(releaseId)}"></script>`);
    if (req.url === assetFor(releaseId)) return res.end(releaseId);
    if (req.url === '/api/v1/stream') {
      res.writeHead(200, { 'Content-Type': 'text/event-stream' });
      res.write('data: start\n\n');
      openStream();
      void streamFinished.then(() => res.end('data: finish\n\n'));
      return;
    }
    res.end(JSON.stringify({ success: true, data: { counts: {} } }));
  };
  pair.frontendPort = (await listen(t, handler)).address().port;
  pair.backendPort = (await listen(t, handler)).address().port;
  await mkdir(join(directory, releaseId, '_next/static'), { recursive: true });
  await writeFile(join(directory, releaseId, '_next/static/page.js'), releaseId);
  return {
    pair, streamStarted, finishStream,
    accepting: value => { accepting = value; },
    brokenViaProxy: value => { brokenViaProxy = value; },
  };
}

test('real nginx keeps requests, previous assets and streams available through cutover and rollback', async t => {
  let nginxBin;
  try {
    nginxBin = (await exec('sh', ['-c', 'command -v nginx'])).stdout.trim();
  } catch {
    t.skip('nginx is not installed');
    return;
  }
  const root = await temp(t);
  const assets = join(root, 'assets');
  const incumbent = await fixturePair(t, 'old', assets);
  const candidate = await fixturePair(t, 'new', assets);
  const reserved = [createServer(), createServer(), createServer(), createServer()];
  for (const held of reserved) {
    held.listen(0, '127.0.0.1');
    await once(held, 'listening');
  }
  const [ingressPort, frontendProxy, backendProxy, proxyStatus] = reserved.map(held => held.address().port);
  for (const held of reserved) await new Promise(resolve => held.close(resolve));
  const targetFile = join(root, 'targets.json');
  const nginxConfig = join(root, 'nginx.conf');
  await writeFile(targetFile, releaseTargetFile(incumbent.pair));
  const proxyBin = join(root, 'release-proxy');
  await exec('go', ['-C', 'backend', 'build', '-o', proxyBin, './cmd/release-proxy'], { timeout: 120_000 });
  const proxy = spawn(proxyBin, ['-targets', targetFile, '-frontend-port', String(frontendProxy),
    '-backend-port', String(backendProxy), '-status-port', String(proxyStatus)], { stdio: 'ignore' });
  t.after(() => proxy.kill('SIGTERM'));
  await writeFile(nginxConfig, [
    `pid ${root}/nginx.pid;`, `error_log ${root}/error.log;`, 'events { worker_connections 128; }',
    `http { access_log off; server { listen 127.0.0.1:${ingressPort};`,
    `location ^~ /__magicpodcast/releases/ { alias ${assets}/; }`,
    `location /api/v1/ { proxy_pass http://127.0.0.1:${backendProxy}; proxy_buffering off; }`,
    `location / { proxy_set_header Host frontend; proxy_pass http://127.0.0.1:${frontendProxy}; } } }`,
  ].join('\n'));
  const nginx = spawn(nginxBin, ['-p', root, '-c', nginxConfig, '-g', 'daemon off;'], { stdio: 'ignore' });
  t.after(async () => {
    if (nginx.exitCode !== null || nginx.signalCode !== null) return;
    const stopped = once(nginx, 'exit');
    nginx.kill('SIGTERM');
    await Promise.race([stopped, sleep(2000, undefined, { ref: false })]);
    if (nginx.exitCode === null && nginx.signalCode === null) nginx.kill('SIGKILL');
  });
  for (let attempt = 0; attempt < 40; attempt++) {
    try {
      if ((await fetch(url(ingressPort, '/ready'))).ok) break;
    } catch { /* nginx is starting */ }
    await sleep(25);
  }
  const config = {
    previous: incumbent.pair, candidate: candidate.pair, profile: 'fixture', targetFile, ingressPort,
  };
  candidate.accepting(false);
  await assert.rejects(switchReleasePair(config), /HTTP 503/);
  assert.equal(await readFile(targetFile, 'utf8'), releaseTargetFile(incumbent.pair));
  candidate.accepting(true);
  candidate.brokenViaProxy(true);
  await assert.rejects(switchReleasePair(config), /HTTP 503/);
  assert.equal(await readFile(targetFile, 'utf8'), releaseTargetFile(incumbent.pair));
  assert.equal((await (await fetch(url(ingressPort, '/ready'))).json()).release_id, 'old');
  candidate.brokenViaProxy(false);

  const stream = fetch(url(ingressPort, '/api/v1/stream')).then(response => response.text());
  await incumbent.streamStarted;
  const traffic = Promise.all(Array.from({ length: 4 }, async () => {
    for (let i = 0; i < 90; i++) {
      const route = ['/ready', '/api/v1/consumption/summary', assetFor('old')][i % 3];
      const response = await fetch(url(ingressPort, route));
      assert.equal(response.status, 200);
      await response.text();
      await sleep(15);
    }
  }));
  await switchReleasePair(config);
  const active = await (await fetch(url(proxyStatus, '/active'))).json();
  assert.equal(active[incumbent.pair.backendPort], 1);
  assert.equal(await (await fetch(url(ingressPort, assetFor('old')))).text(), 'old');
  assert.equal((await (await fetch(url(ingressPort, '/ready'))).json()).release_id, 'new');
  incumbent.finishStream();
  assert.equal(await stream, 'data: start\n\ndata: finish\n\n');
  const drained = await (await fetch(url(proxyStatus, '/active'))).json();
  assert.equal(drained[incumbent.pair.backendPort], undefined);
  await switchReleasePair({ ...config, previous: candidate.pair, candidate: incumbent.pair });
  await traffic;
  assert.equal((await (await fetch(url(ingressPort, '/ready'))).json()).release_id, 'old');
});

test('both origins retain every result beyond the former 24 example limit', async t => {
  const root = await temp(t);
  let total = 0;
  let finish;
  const deployed = new Promise(resolve => { finish = resolve; });
  const fixture = await listen(t, async (req, res) => {
    const id = ++total;
    if (id === 42) finish(0);
    if (id === 7) await sleep(150);
    if (id > 6 && id <= 42) {
      res.statusCode = 503;
      return res.end('private-payload');
    }
    if (id === 49) res.statusCode = 404;
    if (req.url === '/discovery') return res.end('<script src="' + assetFor('old') + '"></script>');
    res.end(JSON.stringify({ status: 'ok', release_id: 'old', success: true, data: {counts:{}} }));
  });
  const other = await listen(t, fixture.listeners('request')[0]);
  const file = join(root, 'full.json');
  const report = await recordContinuity(url(fixture.address().port, '/?private-query'),file,()=>deployed,{
    extraOrigins:[url(other.address().port,'/')],interval:5,timeout:80,requireHealthyStart:true,
  });
  assert.equal(report.requests,50);
  assert.equal(report.failedRequests,37);
  assert.equal(report.failures.length,37);
  assert.equal(report.samples.length,50);
  assert.equal(report.samples.filter(x=>!x.ok).length,37);
  assert.equal(report.samples.filter(x=>x.status===503).length,35);
  assert.ok(report.samples.some(x=>x.error==='TimeoutError'));
  assert.ok(report.samples.some(x=>x.phase==='asset' && x.status===404));
  const content=await readFile(file,'utf8');
  assert.doesNotMatch(content,/private-query|private-payload/);
  assert.deepEqual(JSON.parse(content),report);
});

test('wrong version and deployment exceptions remain visible in separate observations', async t => {
  const root = await temp(t);
  const fixture = await listen(t,(req,res)=>{
    if(req.url==='/discovery')return res.end('<script src="'+assetFor('old')+'"></script>');
    res.end(JSON.stringify({status:'ok',release_id:'old',success:true,data:{counts:{}}}));
  });
  const base=url(fixture.address().port,'/');
  const wrong=await recordContinuity(base,join(root,'wrong.json'),async()=>0,{target:'new'});
  assert.equal(wrong.failedRequests,2);
  assert.ok(wrong.failures.every(x=>x.error==='wrong_release'));
  const failure=join(root,'failed.json');
  await assert.rejects(recordContinuity(base,failure,async()=>{throw Error('deployment exception');}),/deployment exception/);
  assert.equal(JSON.parse(await readFile(failure,'utf8')).deploymentExit,1);
  const recovered=await recordContinuity(base,join(root,'recovered.json'),async()=>0,{target:'old'});
  assert.equal(recovered.failedRequests,0);
  assert.equal(JSON.parse(await readFile(failure,'utf8')).deploymentExit,1);
});
