import assert from 'node:assert/strict';
import { spawnSync } from 'node:child_process';
import { chmod, mkdir, mkdtemp, readdir, readFile, rm, writeFile } from 'node:fs/promises';
import { tmpdir } from 'node:os';
import { join } from 'node:path';
import test from 'node:test';
import { gzipSync } from 'node:zlib';

const projectRoot = new URL('../..', import.meta.url);
const archiveName = (day) => `magicpodcast_202612${String(day).padStart(2, '0')}_033000.db.gz.age`;
const backupFiles = (name) => [name, `${name}.meta`, `${name}.sha256`];

test('prunes only older dated archives and their sidecars after an encrypted copy succeeds', async (t) => {
  const fixture = await mkdtemp(join(tmpdir(), 'magicpodcast-retention-'));
  t.after(() => rm(fixture, { recursive: true, force: true }));
  const local = join(fixture, 'local');
  const offsite = join(fixture, 'Cloud Storage (fixture)', 'backups');
  await mkdir(local);
  await mkdir(offsite, { recursive: true });

  for (let day = 1; day <= 7; day++) {
    for (const name of backupFiles(archiveName(day))) {
      await writeFile(join(offsite, name), 'previous backup');
    }
  }
  const manualBackup = 'magicpodcast_manual.db.gz.age';
  await writeFile(join(offsite, manualBackup), 'manual recovery archive');

  const recipient = join(fixture, 'recipient');
  await writeFile(recipient, 'age1testrecipient');
  const age = join(fixture, 'fixture-age');
  await writeFile(age, '#!/bin/bash\nset -eu\n[ "$1" = -r ] && [ "$3" = -o ]\ncp "$5" "$4"\n');
  await chmod(age, 0o700);
  const newest = archiveName(8);
  const input = join(local, newest.slice(0, -4));
  const status = join(fixture, 'offsite.status');
  await writeFile(input, gzipSync('representative database content'));

  const result = spawnSync('/bin/bash', ['scripts/offsite-backup.sh', input], {
    cwd: projectRoot,
    env: {
      ...process.env,
      MAGICPODCAST_AGE_BIN: age,
      MAGICPODCAST_AGE_RECIPIENT_FILE: recipient,
      MAGICPODCAST_BACKUP_DIR: local,
      MAGICPODCAST_OFFSITE_DIR: offsite,
      MAGICPODCAST_OFFSITE_KEEP: '6',
      MAGICPODCAST_OFFSITE_STATUS_FILE: status,
    },
    encoding: 'utf8',
  });
  assert.equal(result.status, 0, result.stderr);
  const retained = Array.from({ length: 6 }, (_, i) => archiveName(i + 3)).flatMap(backupFiles);
  assert.deepEqual((await readdir(offsite)).sort(), [...retained, manualBackup].sort(), result.stderr);
  assert.match(await readFile(status, 'utf8'), /^status=ok$/m);
});
