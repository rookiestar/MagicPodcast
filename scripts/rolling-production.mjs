import { execFile, spawn } from 'node:child_process';
import { constants } from 'node:fs';
import { access, chmod, cp, lstat, mkdir, open, readFile, rename, rm, stat, symlink, writeFile } from 'node:fs/promises';
import { isAbsolute, join, resolve } from 'node:path';
import { setTimeout as sleep } from 'node:timers/promises';
import { fileURLToPath, pathToFileURL } from 'node:url';
import { promisify } from 'node:util';
import { recordContinuity } from './record-release-continuity.mjs';
import { retainReleaseAssets } from './retain-release-assets.mjs';
import { verifyRelease, verifyPublished, replaceFile } from './switch-release-pair.mjs';

const exec = promisify(execFile);
const origin = port => `http://127.0.0.1:${port}`;
const frontendProxy = 13000;
const backendProxy = 18080;
const proxyStatus = 18083;
const slots = [{ frontendPort: 13001, backendPort: 18081 }, { frontendPort: 13002, backendPort: 18082 }];
const legacyPorts = { frontendPort: 3000, backendPort: 8080 };
const productionIngress = 8088;
const clientIngress = 18089;
const releasePattern = /^[\w-]+$/;
const projectDir = resolve(process.env.MAGICPODCAST_PROJECT_DIR || fileURLToPath(new URL('..', import.meta.url)));
const releaseRoot = resolve(process.env.MAGICPODCAST_RELEASE_ROOT || join(projectDir, '.magicpodcast-releases'));
const trafficFile = join(releaseRoot, 'rolling-targets.json');
const workerLock = join(releaseRoot, 'rolling-workers.lock');
const proxyBinary = join(releaseRoot, 'release-proxy');
const proxyLog = join(releaseRoot, 'release-proxy.log');
const bootstrapWorkers = join(releaseRoot, 'nginx-draining-workers.json');
const nginxConfig = '/opt/homebrew/etc/nginx/servers/magicpodcast.conf';
const nginxBinary = '/opt/homebrew/bin/nginx';
const assetRoot = process.env.MAGICPODCAST_RELEASE_ASSETS_DIR || join(releaseRoot, 'public-assets', '__magicpodcast', 'releases');
const backendDir = join(projectDir, 'backend');
const workflowDB = process.env.MAGICPODCAST_RELEASE_DATABASE_PATH || process.env.MAGICPODCAST_DATABASE_PATH || join(backendDir, 'data/magicpodcast.db');

function values(text) {
  return Object.fromEntries(text.trim().split('\n').map(line => {
    const index = line.indexOf('=');
    return [line.slice(0, index), line.slice(index + 1)];
  }));
}

async function json(url) {
  const response = await fetch(url, { redirect: 'error', signal: AbortSignal.timeout(2500) });
  if (!response.ok) throw new Error(`${url} returned ${response.status}`);
  return response.json();
}

async function until(task, seconds, message) {
  const deadline = Date.now() + seconds * 1000;
  let cause;
  do {
    try {
      const result = await task();
      if (result) return result;
    } catch (error) {
      cause = error;
    }
    await sleep(250);
  } while (Date.now() < deadline);
  throw new Error(message, { cause });
}

function validPlacement(pair) {
  return [legacyPorts, ...slots].some(slot => slot.frontendPort === pair.frontendPort && slot.backendPort === pair.backendPort);
}

function assertPair(pair) {
  if (!pair || typeof pair.releaseId !== 'string' || !releasePattern.test(pair.releaseId) ||
      typeof pair.frontendBuildId !== 'string' || !releasePattern.test(pair.frontendBuildId) ||
      !/^[a-f0-9]{40}$/.test(pair.sha) || !Number.isSafeInteger(pair.schemaVersion) ||
      pair.schemaVersion <= 0 || !validPlacement(pair)) {
    throw new Error('Invalid production release placement');
  }
}

function encodeState(active, previous = null, retiring = null) {
  for (const pair of [active, previous, retiring].filter(Boolean)) assertPair(pair);
  return JSON.stringify({ ...active, previous, retiring }) + '\n';
}

async function readState() {
  const state = JSON.parse(await readFile(trafficFile, 'utf8'));
  assertPair(state);
  if (state.previous) assertPair(state.previous);
  if (state.retiring) assertPair(state.retiring);
  return state;
}

function stageDir(pair) {
  return join(releaseRoot, pair.releaseId);
}

function activationFile(pair) {
  return join(stageDir(pair), 'background-activation');
}

function isLegacy(pair) {
  return pair.frontendPort === legacyPorts.frontendPort;
}

async function makeCandidate(dir, slot) {
  const manifest = values(await readFile(join(dir, 'manifest.env'), 'utf8'));
  const pair = {
    ...slot, releaseId: manifest.release_id, frontendBuildId: manifest.frontend_build_id,
    schemaVersion: Number(manifest.schema_version), sha: manifest.commit,
  };
  assertPair(pair);
  if (resolve(dir) !== stageDir(pair) || manifest.worktree_clean !== 'true' ||
      manifest.backend_port !== String(pair.backendPort) ||
      (await readFile(join(dir, 'frontend.next', 'BUILD_ID'), 'utf8')).trim() !== pair.frontendBuildId) {
    throw new Error('Prepared release does not match the requested production slot');
  }
  await access(join(dir, 'backend.api'), constants.X_OK);
  return pair;
}

export async function prepareFrontend(pair, {
  stage = stageDir(pair), frontend = join(projectDir, 'frontend'),
} = {}) {
  const web = join(stage, 'web');
  try {
    await access(join(web, '.ready'));
    return web;
  } catch (error) {
    if (error.code !== 'ENOENT') throw error;
  }
  await mkdir(web, { recursive: true, mode: 0o700 });
  for (const file of ['next.config.js', 'package.json', 'public']) {
    await cp(join(frontend, file), join(web, file), { recursive: true });
  }
  const dependencies = join(frontend, 'node_modules');
  // Node resolves externals from the real location of a server bundle, not
  // from the symlink that Next uses as its build directory.
  for (const [target, dest] of [
    [join(stage, 'frontend.next'), join(web, '.next')],
    [dependencies, join(web, 'node_modules')],
    [dependencies, join(stage, 'node_modules')],
  ]) {
    try {
      await symlink(target, dest, 'dir');
    } catch (error) {
      if (error.code !== 'EEXIST' || !(await lstat(dest)).isSymbolicLink()) throw error;
    }
  }
  await writeFile(join(web, '.ready'), '');
  return web;
}

async function detach(command, args, { cwd, env = process.env, output }) {
  const log = await open(output, 'a', 0o600);
  try {
    const childEnv = { ...env };
    delete childEnv.RUNNER_TRACKING_ID;
    const child = spawn(command, args, { cwd, env: childEnv, detached: true, stdio: ['ignore', log.fd, log.fd] });
    await new Promise((accept, reject) => {
      child.once('spawn', accept);
      child.once('error', reject);
    });
    child.unref();
    return { pid: child.pid, identity: await processIdentity(child.pid) };
  } finally {
    await log.close();
  }
}

async function listeners(port) {
  try {
    const { stdout } = await exec('lsof', ['-nP', '-t', `-iTCP:${port}`, '-sTCP:LISTEN'], { timeout: 3000 });
    return [...new Set(stdout.trim().split(/\s+/).filter(Boolean))];
  } catch (error) {
    if (error.code === 1 && !error.stdout && !error.stderr) return [];
    throw error;
  }
}

async function processIdentity(pid) {
  try {
    const { stdout } = await exec('ps', ['-p', String(pid), '-o', 'stat=', '-o', 'lstart='], { timeout: 3000 });
    const entry = stdout.trim();
    return !entry || entry.startsWith('Z') ? null : entry.slice(entry.indexOf(' ') + 1).trim();
  } catch (error) {
    if (error.code === 1) return null;
    throw error;
  }
}

async function identify(port, cwd, executable) {
  const found = await listeners(port);
  if (found.length === 0) return null;
  if (found.length !== 1 || !/^\d+$/.test(found[0])) throw new Error(`Ambiguous listener on ${port}`);
  const pid = Number(found[0]);
  const { stdout } = await exec('lsof', ['-a', '-p', String(pid), '-d', 'cwd', '-Fn'], { timeout: 3000 });
  if (!stdout.split('\n').includes('n' + cwd)) throw new Error(`Unexpected process owns port ${port}`);
  if (executable) {
    const { stdout: command } = await exec('ps', ['-ww', '-p', String(pid), '-o', 'command='], { timeout: 3000 });
    if (command.trim() !== executable) throw new Error(`Different executable is listening on port ${port}`);
  }
  const identity = await processIdentity(pid);
  return identity ? { pid, identity } : null;
}

// 部署工具、前端和后台恢复共用父环境。只允许后端在启动时读取生产密钥。
export function productionEnv(baseEnv) {
  const env = { ...baseEnv };
  delete env.MAGICPODCAST_LLM_API_KEY;
  delete env.MAGICPODCAST_API_KEY_FILE;
  return env;
}

export async function backendEnvWithApiKey(baseEnv) {
  const childEnv = productionEnv(baseEnv);
  const file = childEnv.HOME ? join(childEnv.HOME, '.config', 'magicpodcast', 'llm-api-key') : '';
  const unconfigured = () => {
    console.warn('LLM credential source: unconfigured (production file missing or invalid)');
    return childEnv;
  };
  if (!file) return unconfigured();
  try {
    const info = await lstat(file);
    if (!info.isFile() || ![0o400, 0o600].includes(info.mode & 0o7777) || info.uid !== process.getuid() || info.size <= 0 || info.size > 4096) {
      return unconfigured();
    }
    const key = (await readFile(file, 'utf8')).trim();
    if (!key || /\s/.test(key)) return unconfigured();
    childEnv.MAGICPODCAST_LLM_API_KEY = key;
    console.info('LLM credential source: production file');
  } catch {
    return unconfigured();
  }
  return childEnv;
}

async function startPair(pair, { activate = false } = {}) {
  if (isLegacy(pair)) throw new Error('Legacy process must already be running to bootstrap');
  const stage = stageDir(pair);
  const web = join(stage, 'web');
  await access(join(web, '.ready'));
  const activation = activationFile(pair);
  if (!activate) await rm(activation + '.stable', { force: true });
  if (activate) await writeFile(activation, '', { mode: 0o600 });
  const env = {
    ...productionEnv(process.env), MAGICPODCAST_RELEASE_ID: pair.releaseId,
    MAGICPODCAST_FRONTEND_BUILD_ID: pair.frontendBuildId,
    MAGICPODCAST_SERVER_MODE: 'release', MAGICPODCAST_SERVER_HOST: '127.0.0.1',
    MAGICPODCAST_SERVER_PORT: String(pair.backendPort), MAGICPODCAST_DATA_PROFILE: 'production',
    MAGICPODCAST_PRODUCTION_PROFILE_CONFIRM: 'I_UNDERSTAND_THIS_USES_PRODUCTION_DATA',
    MAGICPODCAST_DATABASE_DEBUG: 'false', MAGICPODCAST_BACKGROUND_ACTIVATION: activation,
    MAGICPODCAST_BACKGROUND_LOCK: workerLock, BACKEND_URL: origin(pair.backendPort),
    MAGICPODCAST_NEXT_DIST_DIR: '.next', MAGICPODCAST_ASSET_PREFIX: `/__magicpodcast/releases/${pair.releaseId}`,
  };
  const started = [];
  try {
    const backend = await identify(pair.backendPort, backendDir, join(stage, 'backend.api'));
    if (!backend) {
      started.push(await detach(join(stage, 'backend.api'), [], { cwd: backendDir, env: await backendEnvWithApiKey(env), output: join(stage, 'backend.log') }));
    } else if ((await json(origin(pair.backendPort) + '/health')).release_id !== pair.releaseId) {
      throw new Error('Backend port belongs to a different release');
    }
    const frontend = await identify(pair.frontendPort, web);
    if (!frontend) {
      started.push(await detach(process.execPath, [join(web, 'node_modules', 'next', 'dist', 'bin', 'next'), 'start', '-H', '127.0.0.1', '-p', String(pair.frontendPort)],
        { cwd: web, env, output: join(stage, 'frontend.log') }));
    }
    await until(async () => {
      await verifyRelease(pair.frontendPort, pair.backendPort, pair, 'production', productionIngress);
      return true;
    }, 45, `Release ${pair.releaseId} did not warm up`);
  } catch (error) {
    await Promise.all(started.map(stopOwned));
    throw error;
  }
}

async function permitPatrol(pair) {
  if (isLegacy(pair)) return;
  const backend = await identify(pair.backendPort, backendDir);
  const marker = activationFile(pair);
  if (!backend || (await readFile(marker + '.owner', 'utf8')).trim() !== String(backend.pid)) {
    throw new Error('Patrol requires the verified background owner');
  }
  await replaceFile(marker + '.stable', String(backend.pid));
  await rm(marker + '.patrol-waiting', { force: true });
}

async function activatePair(pair) {
  await writeFile(activationFile(pair), '', { mode: 0o600 });
  await until(async () => {
    const backend = await identify(pair.backendPort, backendDir);
    return backend && (await readFile(activationFile(pair) + '.owner', 'utf8')).trim() === String(backend.pid);
  }, 30, `Background jobs did not become active for ${pair.releaseId}`);
}

async function ensureProxy() {
  if (!(await listeners(proxyStatus)).length) {
    if ((await listeners(frontendProxy)).length || (await listeners(backendProxy)).length) {
      throw new Error('Stable proxy ports are already in use');
    }
    await detach(proxyBinary, ['-targets', trafficFile, '-frontend-port', String(frontendProxy), '-backend-port', String(backendProxy), '-status-port', String(proxyStatus)],
      { cwd: releaseRoot, output: proxyLog });
  } else if (!(await identify(proxyStatus, releaseRoot))) {
    throw new Error('Production release proxy does not own the status port');
  }
  await until(() => json(origin(proxyStatus) + '/active'), 10, 'Release proxy did not become ready');
}

async function verifyIngress(pair) {
  for (const port of [productionIngress, clientIngress]) {
    await verifyPublished(port, pair, 'production');
  }
}

function rewriteUpstream(text, name, from, to) {
  const pattern = new RegExp(`(^[ \\t]*upstream ${name} \\{\\s*server 127\\.0\\.0\\.1:)${from}(;)`, 'gm');
  if ([...text.matchAll(pattern)].length !== 1) throw new Error(`Cannot identify existing ${name} upstream`);
  return text.replace(pattern, (_, open, close) => open + to + close);
}

async function installIngress(pair) {
  const info = await lstat(nginxConfig);
  if (!info.isFile()) throw new Error('Expected a regular production nginx configuration file');
  const before = await readFile(nginxConfig, 'utf8');
  if (before.includes(`server 127.0.0.1:${frontendProxy};`) &&
      before.includes(`server 127.0.0.1:${backendProxy};`)) {
    await verifyIngress(pair);
    return;
  }
  const after = rewriteUpstream(rewriteUpstream(before, 'frontend', legacyPorts.frontendPort, frontendProxy),
    'backend', legacyPorts.backendPort, backendProxy);
  const backup = join(releaseRoot, 'nginx-before-rolling.conf');
  try {
    await writeFile(backup, before, { flag: 'wx', mode: 0o600 });
  } catch (error) {
    if (error.code !== 'EEXIST' || await readFile(backup, 'utf8') !== before) throw error;
  }
  const oldWorkers = [];
  for (const pid of await listeners(productionIngress)) {
    try {
      const { stdout } = await exec('ps', ['-p', pid, '-o', 'command='], { timeout: 3000 });
      if (stdout.includes('nginx: worker process')) oldWorkers.push({ pid, identity: await processIdentity(pid) });
    } catch (error) {
      if (error.code !== 1) throw error;
    }
  }
  await replaceFile(bootstrapWorkers, JSON.stringify(oldWorkers));
  const update = async text => {
    const temp = nginxConfig + '.rolling-' + process.pid;
    await writeFile(temp, text, { flag: 'wx', mode: info.mode & 0o777 });
    await chmod(temp, info.mode & 0o777);
    await rename(temp, nginxConfig);
  };
  try {
    await update(after);
    await exec(nginxBinary, ['-t'], { timeout: 5000 });
    await exec(nginxBinary, ['-s', 'reload'], { timeout: 5000 });
    await verifyIngress(pair);
  } catch (error) {
    await update(before);
    await exec(nginxBinary, ['-t'], { timeout: 5000 });
    await exec(nginxBinary, ['-s', 'reload'], { timeout: 5000 });
    await verifyIngress(pair);
    throw error;
  }
}

async function bootstrap() {
  const current = values(await readFile(join(releaseRoot, 'current.env'), 'utf8'));
  const ready = await json(origin(legacyPorts.backendPort) + '/ready');
  const { stdout } = await exec('git', ['-C', projectDir, 'rev-parse', current.release_id.split('-')[1]]);
  const legacy = {
    ...legacyPorts, releaseId: current.release_id, frontendBuildId: current.frontend_build_id,
    schemaVersion: Number(current.schema_version), sha: stdout.trim(),
  };
  assertPair(legacy);
  if (ready.release_id !== legacy.releaseId) throw new Error('Legacy process differs from current release metadata');
  await verifyIngress(legacy);
  const temporaryProxy = proxyBinary + '.pending';
  await exec('go', ['build', '-o', temporaryProxy, './cmd/release-proxy'], { cwd: backendDir, timeout: 90000 });
  await rename(temporaryProxy, proxyBinary);
  await replaceFile(trafficFile, encodeState(legacy));
  await ensureProxy();
  return legacy;
}

async function drainBootstrapWorkers() {
  const workers = JSON.parse(await readFile(bootstrapWorkers, 'utf8'));
  await until(async () => {
    const living = await Promise.all(workers.map(worker => processIdentity(worker.pid)));
    return !workers.some((worker, index) => worker.identity && worker.identity === living[index]);
  }, 120, 'Previous nginx workers still have connections');
}

async function stopOwned(processInfo) {
  if (!processInfo?.identity || !Number.isSafeInteger(processInfo.pid) || processInfo.pid < 2 ||
      await processIdentity(processInfo.pid) !== processInfo.identity) return;
  try {
    process.kill(processInfo.pid, 'SIGTERM');
  } catch (error) {
    if (error.code === 'ESRCH') return;
    throw error;
  }
  await until(async () => await processIdentity(processInfo.pid) !== processInfo.identity,
    45, `Process ${processInfo.pid} did not terminate gracefully`);
}

async function waitForDrain(pair, { workflows = true } = {}) {
  await until(async () => {
    const connections = await json(origin(proxyStatus) + '/active');
    if (connections[pair.frontendPort] || connections[pair.backendPort]) return false;
    if (!workflows || !await processStillOwnsWork(pair)) return true;
    const { stdout } = await exec('sqlite3', ['-readonly', '-cmd', '.timeout 1000', workflowDB,
      "SELECT EXISTS(SELECT 1 FROM jobs WHERE status IN ('running','finalizing'))"],
    { timeout: 3000 });
    return stdout.trim() === '0';
  }, 120, `Previous release ${pair.releaseId} still has active requests or workflows`);
}

async function pairProcesses(pair) {
  const oldFrontend = isLegacy(pair) ? join(projectDir, 'frontend') : join(stageDir(pair), 'web');
  const frontend = await identify(pair.frontendPort, oldFrontend);
  const backend = await identify(pair.backendPort, backendDir, isLegacy(pair) ? './api' : join(stageDir(pair), 'backend.api'));
  return { frontend, backend };
}

export async function processStillOwnsWork(pair, getIdentity = processIdentity) {
  // During graceful shutdown the listener can close before its jobs stop.
  // Track the original process as well as the port after publishing the route.
  const { backend } = pair.processes ?? await pairProcesses(pair);
  return Boolean(backend && await getIdentity(backend.pid) === backend.identity);
}

async function retirePair(pair) {
  const { frontend, backend } = pair.processes ?? await pairProcesses(pair);
  await Promise.all([stopOwned(frontend), stopOwned(backend)]);
}

export async function promotePair(previous, candidate, {
  publish, verify, drain, retire, activate, rollback, abandon,
}) {
  let retiring = false;
  try {
    await publish(candidate, previous, previous);
    await verify(candidate);
    await drain(previous);
    retiring = true;
    await retire(previous);
    await activate(candidate);
    await verify(candidate);
    await publish(candidate, previous);
  } catch (error) {
    if (!retiring) {
      await rollback(previous, candidate);
      await verify(previous);
      await abandon(candidate);
    }
    throw error;
  }
}

async function switchPair(previous, candidate, phase = () => {}) {
  const saved = await readState();
  const incumbent = { ...previous, processes: await pairProcesses(previous) };
  const publish = (active, previousPair, retiring) => replaceFile(trafficFile, encodeState(active,
    previousPair, retiring && incumbent));
  phase('publish');
  await promotePair(previous, candidate, {
    publish, verify: verifyIngress,
    drain: () => { phase('drain'); return waitForDrain(incumbent); },
    retire: () => { phase('retire'); return retirePair(incumbent); },
    activate: async pair => {
      phase('activate');
      await activatePair(pair);
      phase('verify_owner');
    },
    rollback: (_, abandoned) => {
      phase('restore');
      return replaceFile(trafficFile, encodeState(saved, saved.previous, abandoned));
    },
    abandon: async abandoned => {
      await waitForDrain(abandoned, { workflows: false });
      await retirePair(abandoned);
      await replaceFile(trafficFile, encodeState(saved, saved.previous));
    },
  });
  console.log(`Production traffic and background tasks switched to ${candidate.releaseId}`);
  await permitPatrol(candidate);
}

async function observeCutover(transition, target) {
  const reportPath = process.env.MAGICPODCAST_CUTOVER_REPORT;
  if (!reportPath) return transition();
  let stage;
  const phase = value => { stage = value; };
  const report = await recordContinuity(origin(productionIngress), reportPath, async () => {
    try {
      await transition(phase);
      return 0;
    } finally {
      stage = undefined;
    }
  }, {
    extraOrigins: [origin(clientIngress)], target, phase: () => stage,
    followupMs: 3000,
    requireHealthyStart: true,
  });
  if (report.deploymentExit) throw new Error('Production cutover did not pass its initial health checks');
}

export async function withCandidate(candidate, transition, {
  warm = startPair, state = readState, cleanup = retirePair,
} = {}) {
  try {
    await warm(candidate);
    await transition();
  } catch (error) {
    const current = await state().catch(failure => {
      if (failure.code === 'ENOENT') return null;
      throw failure;
    });
    if (current?.releaseId !== candidate.releaseId && current?.retiring?.releaseId !== candidate.releaseId) {
      await cleanup(candidate);
    }
    throw error;
  }
}

async function buildCandidate(active) {
  if (!assetRoot || !isAbsolute(assetRoot)) throw new Error('Production rolling release requires a versioned asset archive');
  const slot = slots.find(item => item.frontendPort !== active.frontendPort);
  const { stdout } = await exec(join(projectDir, 'scripts', 'release.sh'), ['--prepare'], {
    cwd: projectDir, timeout: 600000, maxBuffer: 1024 * 1024,
    env: {
      ...productionEnv(process.env), BACKEND_URL: origin(slot.backendPort),
      MAGICPODCAST_RELEASE_BACKEND_PORT: String(slot.backendPort),
      MAGICPODCAST_CACHE_SOURCE_ID: active.releaseId,
    },
  });
  const prepared = stdout.match(/^prepared_stage=(.+)$/m)?.[1];
  if (!prepared) throw new Error('Release preparation did not return a verified stage');
  const candidate = await makeCandidate(prepared, slot);
  if (candidate.schemaVersion !== active.schemaVersion) throw new Error('Database schema changes require maintenance activation');
  await prepareFrontend(candidate);
  await retainReleaseAssets(assetRoot, candidate.releaseId, join(prepared, 'frontend.next'));
  return candidate;
}

async function main() {
  const command = process.argv[2];
  if (command === 'ports') {
    const active = await readState();
    console.log(`${active.frontendPort} ${active.backendPort}`);
    return;
  }
  const exists = await stat(trafficFile).then(() => true, error => {
    if (error.code === 'ENOENT') return false;
    throw error;
  });
  if (!exists && command !== 'deploy') throw new Error('Production rolling route has not been installed');
  if (command === 'next-backend-port') {
    const active = await readState();
    console.log(slots.find(item => item.frontendPort !== active.frontendPort).backendPort);
    return;
  }
  if (command === 'maintenance-stop' || command === 'maintenance-activate') {
    if (!/^[1-9]\d*$/.test(process.env.MAGICPODCAST_MAINTENANCE_OWNER_PID ?? '')) {
      throw new Error('Rolling maintenance requires the existing production maintenance owner');
    }
    const active = await readState();
    if (active.retiring) throw new Error('Resolve the current handoff before database maintenance');
    if (command === 'maintenance-stop') {
      await retirePair(active);
      return;
    }
    for (const port of [legacyPorts, ...slots].flatMap(pair => [pair.frontendPort, pair.backendPort])) {
      if ((await listeners(port)).length) throw new Error(`Database maintenance activation requires stopped releases (port ${port})`);
    }
    const slot = slots.find(item => item.frontendPort !== active.frontendPort);
    const candidate = await makeCandidate(process.argv[3], slot);
    candidate.schemaVersion = Number(process.env.MAGICPODCAST_RELEASE_SCHEMA_VERSION_OVERRIDE);
    assertPair(candidate);
    await prepareFrontend(candidate);
    await retainReleaseAssets(assetRoot, candidate.releaseId, join(stageDir(candidate), 'frontend.next'));
    await ensureProxy();
    try {
      await startPair(candidate);
    } catch (error) {
      await retirePair(candidate);
      throw error;
    }
    await replaceFile(trafficFile, encodeState(candidate));
    await activatePair(candidate);
    await verifyIngress(candidate);
    await permitPatrol(candidate);
    return;
  }
  if (command === 'verify') {
    const active = await readState();
    if (active.retiring) throw new Error('Background ownership handoff is still in progress');
    await verifyIngress(active);
    if (!isLegacy(active)) {
      const backend = await identify(active.backendPort, backendDir);
      if (!backend || (await readFile(activationFile(active) + '.owner', 'utf8')).trim() !== String(backend.pid)) {
        throw new Error('Current release does not own the background jobs');
      }
      // 老版本没有巡检许可。新版进程在拿到后台锁后创建等待标记。
      const waiting = await readFile(activationFile(active) + '.patrol-waiting', 'utf8')
        .catch(error => { if (error.code !== 'ENOENT') throw error; return ''; });
      if (waiting.trim() === String(backend.pid)) {
        throw new Error('Daily patrol is waiting for verified handoff');
      }
    }
    return;
  }
  if (command === 'deploy') {
    // Stage and verify the build before changing any live routing.
    const old = exists ? await readState() : {
      ...legacyPorts, schemaVersion: (await json(origin(legacyPorts.backendPort) + '/ready')).schema_version,
    };
    if (old.retiring) throw new Error('A prior transition needs to be completed before deploying');
    const candidate = await buildCandidate(old);
    await withCandidate(candidate, async () => {
      const active = exists ? old : await bootstrap();
      await ensureProxy();
      await observeCutover(async phase => {
        if (isLegacy(active)) {
          // The first reload points both upstreams back to the same incumbent.
          // Let old nginx workers finish direct connections before any retirement.
          await installIngress(active);
          await drainBootstrapWorkers();
          await exec('launchctl', ['kickstart', '-k', `gui/${process.getuid()}/com.magicpodcast.supervisor`]);
        }
        await switchPair(active, candidate, phase);
      }, candidate.releaseId);
    });
  } else if (command === 'rollback') {
    const active = await readState();
    if (active.retiring || !active.previous || isLegacy(active.previous)) {
      throw new Error('No previously verified rolling release is available for rollback');
    }
    if (active.previous.schemaVersion !== active.schemaVersion) throw new Error('Rollback schema mismatch');
    await rm(activationFile(active.previous), { force: true });
    await rm(activationFile(active.previous) + '.owner', { force: true });
    await rm(activationFile(active.previous) + '.stable', { force: true });
    await rm(activationFile(active.previous) + '.patrol-waiting', { force: true });
    await ensureProxy();
    await withCandidate(active.previous, () => switchPair(active, active.previous));
  } else if (command === 'recover') {
    const active = await readState();
    await ensureProxy();
    if (active.retiring) {
      await waitForDrain(active.retiring, { workflows: active.previous?.releaseId === active.retiring.releaseId });
      await retirePair(active.retiring);
    }
    if (isLegacy(active)) {
      await verifyIngress(active);
      if (active.retiring) await replaceFile(trafficFile, encodeState(active, active.previous));
      return;
    }
    await startPair(active, { activate: true });
    await activatePair(active);
    await verifyIngress(active);
    if (active.retiring) {
      const recoveredAt = new Date().toISOString();
      const path = join(releaseRoot, 'diagnostics', 'recovery-' + Date.now() + '-' + process.pid, 'recheck.json');
      const recheck = await recordContinuity(origin(productionIngress), path, async () => 0, {
        extraOrigins: [origin(clientIngress)], target: active.releaseId, phase: () => 'recovery',
      });
      console.log(`Recovery ${active.releaseId} at ${recoveredAt}: ${recheck.requests} requests, ${recheck.failedRequests} failures`);
      if (recheck.failedRequests) throw new Error('Recovery verification failed');
      await replaceFile(trafficFile, encodeState(active, active.previous));
    }
    await permitPatrol(active);
  } else {
    throw new Error('Usage: rolling-production.mjs deploy|rollback|recover|ports');
  }
}

if (process.argv[1] && pathToFileURL(process.argv[1]).href === import.meta.url) {
  main().catch(error => {
    console.error(error.message);
    if (error.cause) console.error(error.cause.message);
    process.exitCode = 1;
  });
}
