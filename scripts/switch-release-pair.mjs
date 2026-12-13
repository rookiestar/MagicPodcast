import { mkdir, readFile, rename, rmdir, unlink, writeFile } from 'node:fs/promises';
import { isAbsolute } from 'node:path';
import { setTimeout as sleep } from 'node:timers/promises';
import { pathToFileURL } from 'node:url';

const origin = port => `http://127.0.0.1:${port}`;

function validatePair(pair) {
  if (!pair || !/^[A-Za-z0-9_-]+$/.test(pair.releaseId) ||
      !/^[A-Za-z0-9_-]+$/.test(pair.frontendBuildId) ||
      !Number.isSafeInteger(pair.schemaVersion) || pair.schemaVersion < 0 ||
      ![pair.frontendPort, pair.backendPort].every(port => Number.isInteger(port) && port > 1024 && port <= 65535)) {
    throw new Error('Invalid release pair');
  }
}

export function releaseTargetFile(pair) {
  validatePair(pair);
  const { frontendPort, backendPort } = pair;
  return JSON.stringify({ frontendPort, backendPort }) + '\n';
}

async function get(port, route) {
  const result = await fetch(origin(port) + route, {
    redirect: 'error', signal: AbortSignal.timeout(1800), headers: { Connection: 'close' },
  });
  if (result.status !== 200) {
    await result.body?.cancel();
    throw new Error(`${route} HTTP ${result.status} on port ${port}`);
  }
  return result;
}

export async function verifyRelease(portFront, portBack, pair, profile, assetPort = portFront) {
  const [frontendReady, backendReady, discovery] = await Promise.all([
    get(portFront, '/ready').then(result => result.json()),
    get(portBack, '/ready').then(result => result.json()),
    get(portFront, '/discovery').then(result => result.text()),
    get(portBack, '/api/v1/consumption/summary').then(result => result.json()).then(result => {
      if (result.success !== true || !result.data?.counts) throw new Error('Summary query is not ready');
    }),
  ]);
  for (const ready of [frontendReady, backendReady]) {
    if (ready.status !== 'ok' || ready.database !== 'ok' || ready.release_id !== pair.releaseId ||
        ready.frontend_build_id !== pair.frontendBuildId || ready.schema_version !== pair.schemaVersion ||
        ready.data_profile !== profile) throw new Error(`Wrong release or database is not ready on port ${portFront}/${portBack}`);
  }
  const prefix = `/__magicpodcast/releases/${pair.releaseId}/_next/static/`;
  const assetPath = discovery.match(/\/__magicpodcast\/releases\/[A-Za-z0-9_-]+\/_next\/static\/[^\s"<>]+\.js/g)
    ?.find(path => path.startsWith(prefix));
  if (!assetPath) throw new Error('Discovery does not serve the release assets');
  const asset = await get(assetPort, assetPath);
  await asset.body?.cancel();
}

export async function verifyPublished(port, pair, profile) {
  let error;
  for (let attempt = 0; attempt < 8; attempt++) {
    try {
      await verifyRelease(port, port, pair, profile);
      return;
    } catch (failure) {
      error = failure;
      await sleep(250);
    }
  }
  throw error;
}

export async function replaceFile(file, value) {
  const staging = `${file}.${process.pid}.pending`;
  try {
    await writeFile(staging, value, { flag: 'wx', mode: 0o600 });
    await rename(staging, file);
  } finally {
    await unlink(staging).catch(error => { if (error.code !== 'ENOENT') throw error; });
  }
}

/**
 * The caller provisions and supervises both pairs. This switches traffic only;
 * the incumbent remains running to drain existing requests and support rollback.
 */
export async function switchReleasePair(config) {
  const { previous, candidate, ingressPort, profile, targetFile } = config;
  validatePair(previous);
  validatePair(candidate);
  if (!['fixture', 'snapshot'].includes(profile) ||
      [8088, 18089].includes(ingressPort) ||
      !Number.isInteger(ingressPort) || ingressPort <= 1024 || ingressPort > 65535 ||
      new Set([previous.frontendPort, previous.backendPort, candidate.frontendPort, candidate.backendPort, ingressPort]).size !== 5 ||
      candidate.schemaVersion !== previous.schemaVersion || candidate.releaseId === previous.releaseId ||
      typeof targetFile !== 'string' || !isAbsolute(targetFile)) {
    throw new Error('Rehearsal requires distinct loopback ports, isolated data and a shared schema version');
  }
  const lock = targetFile + '.switch-lock';
  await mkdir(lock);
  try {
    const before = await readFile(targetFile, 'utf8');
    if (before !== releaseTargetFile(previous)) throw new Error('The routing file does not match the expected incumbent');
    await verifyPublished(ingressPort, previous, profile);
    await verifyRelease(candidate.frontendPort, candidate.backendPort, candidate, profile);
    try {
      await replaceFile(targetFile, releaseTargetFile(candidate));
      await verifyPublished(ingressPort, candidate, profile);
    } catch (error) {
      try {
        await replaceFile(targetFile, before);
        await verifyPublished(ingressPort, previous, profile);
      } catch (rollbackError) {
        throw new AggregateError([error, rollbackError], `Cutover and rollback both failed: ${error.message}; ${rollbackError.message}`);
      }
      throw error;
    }
  } finally {
    await rmdir(lock);
  }
}

if (process.argv[1] && pathToFileURL(process.argv[1]).href === import.meta.url) {
  try {
    const config = JSON.parse(await readFile(process.argv[2], 'utf8'));
    await switchReleasePair(config);
    console.log(`Routing switched to ${config.candidate.releaseId}; previous processes left running.`);
  } catch (error) {
    console.error(error.message);
    process.exitCode = 1;
  }
}
