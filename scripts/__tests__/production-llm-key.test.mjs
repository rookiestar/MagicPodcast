import assert from 'node:assert/strict';
import { execFile } from 'node:child_process';
import { chmod, mkdir, mkdtemp, rm, symlink, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import { promisify } from 'node:util';
import { backendEnvWithApiKey, productionEnv } from '../rolling-production.mjs';

async function fixture(t) {
  const home = await mkdtemp(join(tmpdir(), 'mp-key-test-'));
  t.after(() => rm(home, { recursive: true, force: true }));
  const dir = join(home, '.config', 'magicpodcast');
  await mkdir(dir, { recursive: true });
  const file = join(dir, 'llm-api-key');
  return { file, env: { HOME: home, PATH: process.env.PATH, MAGICPODCAST_LLM_API_KEY: 'obsolete',
    MAGICPODCAST_API_KEY_FILE: join(home, 'dev'), MAGICPODCAST_DATA_PROFILE: 'production' } };
}

async function shell(env, expected) {
  const { stdout, stderr } = await promisify(execFile)('bash', ['-c',
    'set -eu; source scripts/load-api-keys.sh; test "${MAGICPODCAST_LLM_API_KEY:-}" = "$expected"'],
  { env: { ...env, expected } });
  assert.doesNotMatch(stdout + stderr, /obsolete|fixture-value/);
}

test('production launch ignores inherited keys and development paths, including after rotation', async t => {
  const { file, env } = await fixture(t);
  await writeFile(env.MAGICPODCAST_API_KEY_FILE, 'dev-only', {mode: 0o600});
  for (const value of ['fixture-value-one', 'fixture-value-two']) {
    await writeFile(file, value + '\n', {mode: 0o600});
    const backend = await backendEnvWithApiKey(env);
    assert.equal(backend.MAGICPODCAST_LLM_API_KEY, value);
    assert.equal(env.MAGICPODCAST_LLM_API_KEY, 'obsolete');
    assert.equal(productionEnv(env).MAGICPODCAST_LLM_API_KEY, undefined);
    assert.equal(productionEnv(env).MAGICPODCAST_API_KEY_FILE, undefined);
    await shell(env, value);
  }
});

test('production never falls back to a stale credential for an unsafe file', async t => {
  const { file, env } = await fixture(t);
  for (const change of [
    async () => {},
    () => writeFile(file, '  ', {mode: 0o600}),
    () => writeFile(file, 'a b'),
    () => writeFile(file, 'x'.repeat(4097)),
    async () => { await writeFile(file, 'fixture-value'); await chmod(file, 0o644); },
    async () => { await rm(file); await writeFile(env.MAGICPODCAST_API_KEY_FILE, 'fixture-value', {mode: 0o600}); await symlink(env.MAGICPODCAST_API_KEY_FILE, file); },
  ]) {
    await change();
    assert.equal((await backendEnvWithApiKey(env)).MAGICPODCAST_LLM_API_KEY, undefined);
    await shell(env, '');
  }
});

test('development keeps the isolated stack’s explicitly supplied credential', async t => {
  const { env } = await fixture(t);
  const dev = {...env, MAGICPODCAST_DATA_PROFILE:'fixture'};
  await shell(dev, 'obsolete');
  await writeFile(dev.MAGICPODCAST_API_KEY_FILE, 'dev-only', {mode: 0o600});
  delete dev.MAGICPODCAST_LLM_API_KEY;
  await shell(dev, 'dev-only');
});
