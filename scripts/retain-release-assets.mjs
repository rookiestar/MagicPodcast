import { chmod, cp, lstat, mkdir, mkdtemp, rename, rm, stat } from 'node:fs/promises';
import { join } from 'node:path';
import { pathToFileURL } from 'node:url';

export async function retainReleaseAssets(root, release, dist) {
  if (!/^[A-Za-z0-9_-]+$/.test(release)) throw new Error('Invalid release ID');
  const staticDir = join(dist, 'static');
  if (!(await lstat(staticDir)).isDirectory()) throw new Error('Release static assets are missing');
  const destination = join(root, release);
  await mkdir(root, { recursive: true });
  try {
    if ((await stat(join(destination, '_next', 'static'))).isDirectory()) return;
  } catch (error) {
    if (error.code !== 'ENOENT') throw error;
  }
  const staging = await mkdtemp(join(root, '.publish-'));
  try {
    await mkdir(join(staging, '_next'), { mode: 0o755 });
    await cp(staticDir, join(staging, '_next', 'static'), {
      recursive: true, errorOnExist: true, force: false,
      filter: async source => {
        const entry = await lstat(source);
        if (!entry.isDirectory() && !entry.isFile()) throw new Error('Static assets must contain only files and directories');
        return true;
      },
    });
    // nginx workers need to traverse the saved release directory.
    await chmod(staging, 0o755);
    try {
      await rename(staging, destination);
    } catch (error) {
      if (!['EEXIST', 'ENOTEMPTY'].includes(error.code) ||
          !(await stat(join(destination, '_next', 'static'))).isDirectory()) throw error;
    }
  } finally {
    await rm(staging, { force: true, recursive: true });
  }
}

if (process.argv[1] && pathToFileURL(process.argv[1]).href === import.meta.url) {
  const [root, release, dist] = process.argv.slice(2);
  if (!root || !release || !dist) {
    console.error('Usage: retain-release-assets.mjs <public-assets-root> <release-id> <frontend-dist>');
    process.exitCode = 2;
  } else {
    await retainReleaseAssets(root, release, dist).catch(error => {
      console.error(error.message);
      process.exitCode = 1;
    });
  }
}
