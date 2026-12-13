import { execFile } from 'node:child_process';
import { appendFile, readFile, writeFile } from 'node:fs/promises';
import { performance } from 'node:perf_hooks';
import { setTimeout as sleep } from 'node:timers/promises';
import { pathToFileURL } from 'node:url';
import { promisify } from 'node:util';

const exec = promisify(execFile);
const origin = 'http://127.0.0.1:8088';
const standardSeconds = 60;
const shortSeconds = 30;
const intervalSeconds = 3;
const captureRequestTimeoutMs = 5000;
const captureRetryDelayMs = 1000;
const captureAttempts = 3;
const releaseIdPattern = /^(\d{8}T\d{6}Z)-([0-9a-f]{7,40})-\d+$/;

const backend = port => `http://127.0.0.1:${port}`;
const validBackendPort = port => [8080, 18081, 18082].includes(port);

async function backendProcess(port) {
  if (!validBackendPort(port)) throw new Error('Invalid backend listener port');
  const { stdout } = await exec('lsof', ['-nP', '-t', `-iTCP:${port}`, '-sTCP:LISTEN'], { timeout: 3000 });
  const pids = new Set(stdout.trim().split(/\s+/));
  const [pid] = pids;
  if (pids.size !== 1 || !/^[1-9]\d*$/.test(pid)) throw new Error(`Expected one backend listener on port ${port}`);
  const { stdout: started } = await exec('ps', ['-p', pid, '-o', 'lstart='], {
    timeout: 3000, env: { ...process.env, LC_ALL: 'C' },
  });
  const startedAt = started.trim();
  if (!startedAt) throw new Error('Backend process start time is unavailable');
  return { pid, startedAt };
}

async function load(url, format = 'json', timeoutMs = 2500) {
  const response = await fetch(url, { redirect: 'error', signal: AbortSignal.timeout(timeoutMs) });
  if (response.status !== 200) throw Object.assign(new Error(`HTTP ${response.status}`), { status: response.status });
  return format === 'text' ? response.text() : response.json();
}

function checkReady(ready, release) {
  if (ready.status !== 'ok' || ready.database !== 'ok' ||
      ready.data_profile !== 'production' || ready.build_mode !== 'release' ||
      ready.release_id !== release.release_id || ready.frontend_build_id !== release.frontend_build_id) {
    throw new Error('Production readiness or release identity did not match the baseline');
  }
}

function checkBaseline(baseline, run) {
  const releaseSha = typeof baseline?.releaseId === 'string'
    ? releaseIdPattern.exec(baseline.releaseId)?.[2]
    : null;
  if (!baseline || baseline.runId !== run.runId || baseline.runAttempt !== run.runAttempt ||
      !/^[1-9]\d*$/.test(run.runId) || !/^[1-9]\d*$/.test(run.runAttempt) ||
      typeof baseline.sha !== 'string' || !/^[0-9a-f]{40}$/.test(baseline.sha) ||
      !releaseSha || !baseline.sha.startsWith(releaseSha) ||
      typeof baseline.frontendBuildId !== 'string' || !/^[\w-]+$/.test(baseline.frontendBuildId) ||
      typeof baseline.pid !== 'string' || !/^[1-9]\d*$/.test(baseline.pid) ||
      typeof baseline.startedAt !== 'string' || !baseline.startedAt.trim()) {
    throw new Error('Deployment baseline is invalid or belongs to a different workflow run');
  }
}

function supersedingRelease(baseline, backendReady, originReady) {
  const version = backendReady?.release_id;
  const timestamp = typeof version === 'string' && releaseIdPattern.exec(version)?.[1];
  if (!timestamp || timestamp <= releaseIdPattern.exec(baseline.releaseId)[1] ||
      !backendReady.frontend_build_id || !originReady) return null;
  try {
    checkReady(backendReady, backendReady);
    checkReady(originReady, backendReady);
  } catch {
    return null;
  }
  return version;
}

async function checkCaptureProcess(first, readProcess) {
  const current = await readProcess();
  if (first.pid !== current.pid || first.startedAt !== current.startedAt) {
    throw new Error('Backend process changed while capturing the deployment baseline');
  }
}

function isTransientCaptureError(error) {
  return ['TimeoutError', 'AbortError'].includes(error.name)
    || [502, 503, 504].includes(error.status)
    || ['ECONNREFUSED', 'ECONNRESET', 'UND_ERR_CONNECT_TIMEOUT', 'UND_ERR_SOCKET'].includes(error.cause?.code);
}

export async function capture(run, sha, {
  backendPort = 8080, readProcess = () => backendProcess(backendPort), get = load, delay = sleep, log = console.log,
} = {}) {
  if (!validBackendPort(backendPort)) throw new Error('Invalid backend listener port');
  const first = await readProcess();
  for (let attempt = 1; ; attempt++) {
    let ready;
    try {
      ready = await get(`${backend(backendPort)}/ready`, 'json', captureRequestTimeoutMs);
    } catch (error) {
      const failure = `Deployment baseline /ready attempt ${attempt}/${captureAttempts}: ${error.cause?.code ?? error.message}`;
      if (!isTransientCaptureError(error) || attempt === captureAttempts) {
        throw new Error(failure, { cause: error });
      }
      log(`${failure}. Retrying in ${captureRetryDelayMs}ms.`);
      await delay(captureRetryDelayMs);
      // A retry must never replace the process identity recorded before cleanup.
      await checkCaptureProcess(first, readProcess);
      continue;
    }
    checkReady(ready, ready);
    await checkCaptureProcess(first, readProcess);
    const baseline = {
      ...run, sha, releaseId: ready.release_id, frontendBuildId: ready.frontend_build_id, ...first,
      ...(backendPort !== 8080 && { backendPort }),
    };
    checkBaseline(baseline, run);
    return baseline;
  }
}

export async function observationDuration(directory, previousSha, targetSha) {
  if (previousSha === targetSha || ![previousSha, targetSha].every(sha => /^[0-9a-f]{40}$/.test(sha))) {
    return standardSeconds;
  }
  try {
    const config = { cwd: directory, timeout: 5000 };
    await exec('git', ['merge-base', '--is-ancestor', previousSha, targetSha], config);
    const { stdout } = await exec('git', ['diff', '--name-only', '--no-renames', '-z', previousSha, targetSha, '--'], config);
    const paths = stdout.split('\0').slice(0, -1);
    if (paths.length && paths.every(name => /^frontend\/(?:src\/(?:components|styles)|public)\//.test(name))) {
      return shortSeconds;
    }
  } catch {
    // When the previous release cannot be established, use the full observation.
  }
  return standardSeconds;
}

export async function observe(baseline, run, {
  observationSeconds = standardSeconds,
  readProcess = () => backendProcess(baseline.backendPort ?? 8080), get = load, now = () => performance.now(), delay = sleep, log = console.log,
} = {}) {
  checkBaseline(baseline, run);
  const backendPort = baseline.backendPort ?? 8080;
  if (!validBackendPort(backendPort)) throw new Error('Invalid backend listener port');
  if (observationSeconds !== standardSeconds && observationSeconds !== shortSeconds) {
    throw new Error('Observation must run for 30 or 60 seconds');
  }
  const release = { release_id: baseline.releaseId, frontend_build_id: baseline.frontendBuildId };
  const failures = [];
  let passed = 0;
  const checks = [
    ['/ready (backend)', () => get(`${backend(backendPort)}/ready`)],
    ['/ready (origin)', () => get(`${origin}/ready`)],
    ['/api/v1/consumption/summary', async () => {
      const data = await get(`${origin}/api/v1/consumption/summary`);
      if (data.success !== true || !data.data?.counts) throw new Error('Invalid API response');
    }],
    ['/discovery', async () => {
      const html = await get(`${origin}/discovery`, 'text');
      if (!html.includes(`/__magicpodcast/releases/${baseline.releaseId}/_next/static/`)) {
        throw new Error('Frontend is not serving the expected release assets');
      }
    }],
  ];
  const started = now();
  log(`Observing ${baseline.releaseId} after deploy run ${run.runId}, backend PID ${baseline.pid}`);
  for (let second = 0; second <= observationSeconds; second += intervalSeconds) {
    await delay(Math.max(0, Math.ceil(started + second * 1000 - now())));
    const processCheck = readProcess().then(({ pid, startedAt }) => {
      if (pid !== baseline.pid || startedAt !== baseline.startedAt) {
        throw new Error(`Backend process changed (expected PID ${baseline.pid}, observed ${pid})`);
      }
    });
    const outcomes = await Promise.allSettled([processCheck, ...checks.map(([, check]) => check())]);
    const [, backendReady, originReady] = outcomes;
    const newer = second === 0 && supersedingRelease(baseline, backendReady.value, originReady.value);
    if (newer) return { supersededBy: newer };

    outcomes.forEach((outcome, index) => {
      try {
        if (outcome.status === 'rejected') throw outcome.reason;
        if (index === 1 || index === 2) checkReady(outcome.value, release);
        if (index > 0) passed += 1;
      } catch (error) {
        const label = index === 0 ? 'backend process' : checks[index - 1][0];
        failures.push(`+${second}s ${label}: ${error.cause?.code ?? error.message}`);
        log(failures.at(-1));
      }
    });
    if (second % 15 === 0) log(`+${second}s: ${passed} requests passed`);
  }
  return { passed, total: (observationSeconds / intervalSeconds + 1) * checks.length, elapsed: (now() - started) / 1000, failures };
}

async function main() {
  const [mode, file, ...args] = process.argv.slice(2);
  const run = { runId: process.env.DEPLOY_RUN_ID, runAttempt: process.env.DEPLOY_RUN_ATTEMPT };
  if (mode === 'duration' && file && args.length === 2) {
    console.log(await observationDuration(file, ...args));
  } else if (mode === 'capture' && file) {
    const baseline = await capture(run, process.env.DEPLOY_SHA, {
      backendPort: Number(process.env.MAGICPODCAST_OBSERVE_BACKEND_PORT || 8080),
    });
    await writeFile(file, JSON.stringify(baseline) + '\n', { mode: 0o600 });
    console.log(`Captured ${baseline.releaseId}, backend PID ${baseline.pid}`);
  } else if (mode === 'observe' && file) {
    const baseline = JSON.parse(await readFile(file, 'utf8'));
    const { passed, total, elapsed, failures, supersededBy } = await observe(baseline, run, {
      observationSeconds: args.length ? Number(args[0]) : standardSeconds,
    });
    if (supersededBy) {
      const summary = `Post-deploy observation skipped: ${baseline.releaseId} was superseded by ${supersededBy} before observation and was not verified.`;
      console.log(`::notice::${summary}`);
      if (process.env.GITHUB_STEP_SUMMARY) await appendFile(process.env.GITHUB_STEP_SUMMARY, summary + '\n');
      process.exitCode = 1;
      return;
    }
    const summary = `Post-deploy observation: ${failures.length ? 'FAILED' : 'passed'} in ${elapsed.toFixed(1)}s; ${passed}/${total} requests passed; baseline PID ${baseline.pid}.`;
    console.log(summary);
    if (process.env.GITHUB_STEP_SUMMARY) await appendFile(process.env.GITHUB_STEP_SUMMARY, summary + '\n');
    if (failures.length) process.exitCode = 1;
  } else {
    throw new Error('Usage: observe-production-release.mjs capture|observe <baseline.json> [seconds] or duration <repo> <previous-sha> <target-sha>');
  }
}

if (process.argv[1] && import.meta.url === pathToFileURL(process.argv[1]).href) {
  await main().catch(error => {
    console.error(error.message);
    process.exitCode = 1;
  });
}
