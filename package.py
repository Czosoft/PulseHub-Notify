"""Build the optional offline Docker plugin for both Hub architectures."""
from pathlib import Path
from zipfile import ZipFile, ZipInfo, ZIP_DEFLATED
import hashlib
import os
import subprocess
import tempfile
import time

root = Path(__file__).resolve().parent
dist = root / 'dist'
dist.mkdir(exist_ok=True)
output = dist / 'PulseHub-Notify.zip'
prefix = 'plugins/notify/'
with tempfile.TemporaryDirectory(dir=dist) as tmp:
    files = {}
    for name in ['Dockerfile', '.dockerignore', 'compose.yaml', 'notify.sh', 'plugin.json', 'README.md', 'LICENSE', 'LICENSE-go.txt']:
        files[name] = (root / name).read_bytes().replace(b'\r\n', b'\n')
    for arch, machine in [('amd64', 62), ('arm64', 183)]:
        name = 'notify-linux-' + arch
        target = Path(tmp) / name
        subprocess.run(['go', 'build', '-trimpath', '-buildvcs=false', '-ldflags=-s -w', '-o', str(target), '.'],
                       cwd=root, env=dict(os.environ, CGO_ENABLED='0', GOOS='linux', GOARCH=arch), check=True)
        data = target.read_bytes()
        assert data[:4] == b'\x7fELF' and int.from_bytes(data[18:20], 'little') == machine
        files[name] = data
    files['SHA256SUMS'] = ''.join(hashlib.sha256(data).hexdigest() + '  ' + name + '\n'
                                  for name, data in files.items()).encode()
    archive = Path(tmp) / 'plugin.zip'
    with ZipFile(archive, 'w', ZIP_DEFLATED) as package:
        built_at = time.localtime()[:6]
        for name, data in files.items():
            entry = ZipInfo(prefix + name, built_at)
            entry.create_system = 3
            entry.external_attr = (0o100755 if name == 'notify.sh' else 0o100644) << 16
            package.writestr(entry, data, compress_type=ZIP_DEFLATED)
    with ZipFile(archive) as package:
        assert package.testzip() is None
    archive.replace(output)
print(output)
