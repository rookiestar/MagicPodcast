import { spawn } from 'node:child_process';
import { appendFile, mkdir, readFile, writeFile } from 'node:fs/promises';
import { dirname } from 'node:path';
import { setTimeout as sleep } from 'node:timers/promises';
import { pathToFileURL } from 'node:url';

const routes = ['/ready', '/discovery', '/api/v1/consumption/summary'];

const asset = /\/__magicpodcast\/releases\/[A-Za-z0-9_-]+\/_next\/static\/[A-Za-z0-9_./-]+\.js(?=[\s"<>]|$)/;

export async function recordContinuity(origin, file, deploy, {
  interval = 1000, timeout = 2000, extraOrigins = [], followupMs = 0, requireHealthyStart = false, phase = () => undefined, target = null,
} = {}) {
  const origins = [origin, ...extraOrigins].map(value => {
    const base = new URL(value);
    if (!['https:', 'http:'].includes(base.protocol) || base.username || base.password) throw new Error('Invalid probe origin');
    return base;
  });
  const report = { startedAt: new Date().toISOString(), finishedAt: null, rounds: 0, requests: 0,
    failedRequests: 0, failures: [], samples: [], previousAssetChecked: false, deploymentExit: null };
  const previousAssets = new Map();
  function identity(value) {
    return typeof value === 'string' && /^[A-Za-z0-9_-]{1,96}$/.test(value) ? value : null;
  }
  async function probe(base, route, type, rememberAsset = false) {
    const start = performance.now();
    const item = { round: type === 'asset' ? report.rounds : report.rounds + 1, origin: base.origin, route,
      phase: identity(phase()) ?? stage,
      startedAt: new Date().toISOString(), target: identity(target), observed: null };
    if (type === 'asset') item.observed = identity(route.split('/')[3]);
    report.samples.push(item);
    try {
      const failure = await request(base, route, type, rememberAsset, item);
      Object.assign(item, failure, { ok: !failure });
      return failure;
    } finally {
      item.elapsedMs = performance.now() - start;
      item.finishedAt = new Date().toISOString();
    }
  }
  async function request(base, route, type, rememberAsset, item) {
    try {
      const response = await fetch(new URL(route, base), {
        redirect: 'error', signal: AbortSignal.timeout(timeout),
      });
      item.status = response.status;
      if (response.status !== 200) {
        await response.body?.cancel();
        return { route, status: response.status };
      }
      if (type === 'asset') {
        await response.body?.cancel();
      } else if (route === '/discovery') {
        const html = await response.text();
        const match = html.match(asset);
        if (!match) return { route, error: 'versioned_asset_missing' };
        item.observed = identity(match[0].split('/')[3]);
        if (rememberAsset) previousAssets.set(base, match[0]);
      } else {
        const data = await response.json();
        if (route === '/ready') item.observed = identity(data.release_id);
        if (route === '/ready' ? data.status !== 'ok' : data.success !== true || !data.data?.counts) {
          return { route, error: 'unexpected_response' };
        }
      }
    } catch (error) {
      const code = error.cause?.code ?? error.name;
      const safe = /^(TimeoutError|AbortError|TypeError|SyntaxError|Error|E[A-Z_]+|UND_ERR_[A-Z_]+)$/;
      return { route, error: safe.test(code) ? code : 'request_failed' };
    }
  }

  function addFailures(results) {
    report.requests += results.length;
    for (const result of results) {
      if (!result) continue;
      report.failedRequests++;
    }
  }

  let stage = 'before';
  async function round(rememberAsset = false) {
    addFailures(await Promise.all(origins.flatMap(base => routes.map(async route => {
      const failure = await probe(base, route, undefined, rememberAsset);
      return failure && { ...failure, origin: base.origin };
    }))));
    const current = report.samples.slice(-origins.length * routes.length);
    for (const item of current) {
      const peer = current.find(other => other.origin === item.origin && other.route === '/ready');
      item.serving = peer?.observed ?? null;
      if (stage === 'after' && item.target && item.route !== routes[2] && item.target !== item.observed && item.ok) {
        item.ok = false;
        item.error = 'wrong_release';
        report.failedRequests++;
      }
    }
    report.rounds++;
  }

  let deploymentError;
  await round(true);
  if (requireHealthyStart && report.failedRequests > 0) {
    report.deploymentExit = 1;
  } else {
    stage = 'transition';
    let done = false;
    const deployment = Promise.resolve().then(deploy).catch(error => {
      deploymentError = error;
      return 1;
    }).finally(() => { done = true; });
    while (!done) {
      await Promise.race([sleep(interval, undefined, { ref: false }), deployment]);
      if (!done) await round();
    }
    report.deploymentExit = await deployment;
    stage = report.deploymentExit ? 'failed' : 'after';
    await round();
    if (report.deploymentExit === 0 && followupMs > 0) {
      const deadline = Date.now() + followupMs;
      do {
        await sleep(Math.max(0, Math.min(interval, deadline - Date.now())));
        await round();
      } while (Date.now() < deadline);
    }
  }
  if (previousAssets.size > 0) {
    stage = 'asset';
    report.previousAssetChecked = true;
    addFailures(await Promise.all([...previousAssets].map(async ([base, path]) => {
      const failure = await probe(base, path, 'asset');
      return failure && { ...failure, origin: base.origin };
    })));
  }
  report.failures = report.samples.filter(item => !item.ok).map(item => ({ ...item, at: item.finishedAt }));
  report.finishedAt = new Date().toISOString();
  try {
    await mkdir(dirname(file), { recursive: true });
    await writeFile(file, JSON.stringify(report) + '\n', { mode: 0o600 });
  } catch (error) {
    console.error('Could not persist cutover evidence');
    if (requireHealthyStart || target) throw new Error('Cannot store cutover evidence', { cause: error });
  }
  if (deploymentError) throw deploymentError;
  return report;
}

function runCommand([executable, ...args]) {
  return new Promise(resolve => {
    const child = spawn(executable, args, { stdio: 'inherit' });
    child.once('error', () => resolve(127));
    child.once('close', (code, signal) => resolve(code ?? (signal ? 128 : 1)));
  });
}

async function runWithCutoverReport(command, file) {
  const exit = await runCommand(command);
  const report = await readFile(file, 'utf8').catch(error => {
    // A failure during preparation never enters the cutover window.
    if (exit && error.code === 'ENOENT') return null;
    throw error;
  });
  if (report === null) return { deploymentExit: exit };
  const evidence = JSON.parse(report);
  return { ...evidence, deploymentExit: exit || evidence.deploymentExit };
}

if (process.argv[1] && pathToFileURL(process.argv[1]).href === import.meta.url) {
  const [origin, file, separator, ...command] = process.argv.slice(2);
  if (!origin || !file || separator !== '--' || !command.length) {
    console.error('Usage: record-release-continuity.mjs <origin> <report.json> -- <deploy-command> [args...]');
    process.exitCode = 2;
  } else {
    try {
      const requireContinuity = process.env.MAGICPODCAST_ROLLING_RELEASE === 'true';
      const clientOrigin = process.env.MAGICPODCAST_CUTOVER_CLIENT_ORIGIN;
      const report = process.env.MAGICPODCAST_CUTOVER_REPORT === file
        ? await runWithCutoverReport(command, file)
        : await recordContinuity(origin, file, () => runCommand(command), {
          extraOrigins: clientOrigin ? [clientOrigin] : [],
          followupMs: requireContinuity ? 60000 : 0,
          requireHealthyStart: requireContinuity,
        });
      const summary = report.rounds === undefined
        ? 'Cutover probes did not run before deployment stopped.'
        : `Cutover probes: ${report.requests} requests, ${report.failedRequests} failures, ${report.rounds} rounds.`;
      console.log(summary);
      if (report.failedRequests && process.env.GITHUB_ACTIONS) console.log(`::warning::${summary}`);
      if (process.env.GITHUB_STEP_SUMMARY) {
        await appendFile(process.env.GITHUB_STEP_SUMMARY, summary + '\n').catch(error => {
          console.error(`Could not write cutover summary: ${error.message}`);
        });
      }
      process.exitCode = report.deploymentExit || (requireContinuity && report.failedRequests ? 1 : 0);
    } catch {
      console.error('Cutover probe or evidence collection failed');
      process.exitCode = 1;
    }
  }
}
