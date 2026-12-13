import { spawn } from 'node:child_process';
import { appendFile, mkdir, writeFile } from 'node:fs/promises';
import { dirname } from 'node:path';
import { setTimeout as sleep } from 'node:timers/promises';
import { pathToFileURL } from 'node:url';

const routes = ['/ready', '/discovery', '/api/v1/consumption/summary'];
const maxExamples = 24;
const asset = /\/__magicpodcast\/releases\/[A-Za-z0-9_-]+\/_next\/static\/[^\s"<>]+\.js/;

export async function recordContinuity(origin, file, command, { interval = 1000, timeout = 2000 } = {}) {
  const base = new URL(origin);
  if (!['https:', 'http:'].includes(base.protocol) || base.username || base.password) throw new Error('Invalid probe origin');
  const report = { startedAt: new Date().toISOString(), finishedAt: null, rounds: 0, requests: 0,
    failedRequests: 0, failures: [], previousAssetChecked: false, deploymentExit: null };
  let previousAsset;
  async function probe(route, type, rememberAsset = false) {
    try {
      const response = await fetch(new URL(route, base), {
        redirect: 'error', signal: AbortSignal.timeout(timeout),
      });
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
        if (rememberAsset) previousAsset = match[0];
      } else {
        const data = await response.json();
        if (route === '/ready' ? data.status !== 'ok' : data.success !== true || !data.data?.counts) {
          return { route, error: 'unexpected_response' };
        }
      }
    } catch (error) {
      return { route, error: error.cause?.code ?? error.name };
    }
  }

  function addFailures(results) {
    report.requests += results.length;
    for (const result of results) {
      if (!result) continue;
      report.failedRequests++;
      if (report.failures.length < maxExamples) report.failures.push({ at: new Date().toISOString(), ...result });
    }
  }

  async function round(rememberAsset = false) {
    addFailures(await Promise.all(routes.map(route => probe(route, undefined, rememberAsset))));
    report.rounds++;
  }

  await round(true);
  let done = false;
  const child = spawn(command[0], command.slice(1), { stdio: 'inherit' });
  const deployment = new Promise(resolve => {
    child.once('error', () => resolve(127));
    child.once('close', (code, signal) => resolve(code ?? (signal ? 128 : 1)));
  }).then(code => { done = true; return code; });
  while (!done) {
    await Promise.race([sleep(interval, undefined, { ref: false }), deployment]);
    if (!done) await round();
  }
  report.deploymentExit = await deployment;
  await round();
  if (previousAsset) {
    report.previousAssetChecked = true;
    addFailures([await probe(previousAsset, 'asset')]);
  }
  report.finishedAt = new Date().toISOString();
  try {
    await mkdir(dirname(file), { recursive: true });
    await writeFile(file, JSON.stringify(report, null, 2) + '\n', { mode: 0o600 });
  } catch (error) {
    console.error(`Could not persist cutover evidence: ${error.message}`);
  }
  return report;
}

if (process.argv[1] && pathToFileURL(process.argv[1]).href === import.meta.url) {
  const [origin, file, separator, ...command] = process.argv.slice(2);
  if (!origin || !file || separator !== '--' || !command.length) {
    console.error('Usage: record-release-continuity.mjs <origin> <report.json> -- <deploy-command> [args...]');
    process.exitCode = 2;
  } else {
    try {
      const report = await recordContinuity(origin, file, command);
      const summary = `Cutover probes: ${report.requests} requests, ${report.failedRequests} failures, ${report.rounds} rounds.`;
      console.log(summary);
      if (report.failedRequests && process.env.GITHUB_ACTIONS) console.log(`::warning::${summary}`);
      if (process.env.GITHUB_STEP_SUMMARY) {
        await appendFile(process.env.GITHUB_STEP_SUMMARY, summary + '\n').catch(error => {
          console.error(`Could not write cutover summary: ${error.message}`);
        });
      }
      process.exitCode = report.deploymentExit;
    } catch (error) {
      console.error(error.message);
      process.exitCode = 1;
    }
  }
}
