#!/usr/bin/env node
// niq-acp launcher: forwards to the platform-specific binary installed as an
// optional dependency (@niq.run/niq-acp-<os>-<arch>).
//
// Unlike the CLI wrapper this one must NOT use spawnSync: ACP is a bidirectional
// JSON-RPC protocol over stdin/stdout, so the parent's streams are inherited and
// the wrapper stays attached until the agent exits. Nothing is printed on
// success — stdout belongs to the protocol.

'use strict';

const os = require('os');
const path = require('path');
const { spawn } = require('child_process');

const platform = os.platform();
const arch = os.arch();

const archMap = { x64: 'x64', arm64: 'arm64' };
const osMap = { darwin: 'darwin', linux: 'linux', win32: 'win32' };

const pkgOs = osMap[platform];
const pkgArch = archMap[arch];
if (!pkgOs || !pkgArch) {
  console.error(`niq-acp: unsupported platform ${platform}/${arch}`);
  process.exit(1);
}

let subpkg;
try {
  subpkg = require.resolve(`@niq.run/niq-acp-${pkgOs}-${pkgArch}/package.json`);
} catch (e) {
  console.error(
    `niq-acp: binary package @niq.run/niq-acp-${pkgOs}-${pkgArch} is not installed.\n` +
      'Try reinstalling with:\n\n  npm install @niq.run/niq-acp --force\n'
  );
  process.exit(1);
}

const bin = path.join(path.dirname(subpkg), 'bin', 'niq-acp');
const binExe = platform === 'win32' ? bin + '.exe' : bin;

const child = spawn(binExe, process.argv.slice(2), { stdio: 'inherit' });
child.on('error', (err) => {
  console.error('niq-acp: failed to launch binary: ' + err.message);
  process.exit(1);
});
child.on('exit', (code, signal) => {
  if (signal) {
    // Re-raise the signal so the editor sees the same termination it caused.
    process.kill(process.pid, signal);
    return;
  }
  process.exit(code === null ? 1 : code);
});
