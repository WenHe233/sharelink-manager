"""Create the corresponding-source archive from an explicit project allowlist."""
import hashlib
import json
from pathlib import Path
import zipfile

root = Path(__file__).resolve().parent.parent
version = json.loads((root / 'wails.json').read_text(encoding='utf-8'))['info']['productVersion']
release = root / 'release'
release.mkdir(exist_ok=True)
files = set(root.glob('*.go'))
files.update(root / name for name in ['go.mod', 'go.sum', 'wails.json', 'README.md', 'CHANGELOG.md', 'LICENSE', 'UPSTREAM.md', 'THIRD_PARTY_NOTICES.txt', '.gitignore', '.gitattributes'])
for directory in ['.github', 'internal', 'frontend/src', 'frontend/public', 'scripts', 'docs']:
    folder = root / directory
    if folder.exists():
        files.update(p for p in folder.rglob('*') if p.is_file() and '__pycache__' not in p.parts)
files.update(root / 'frontend' / name for name in ['index.html', 'package.json', 'package-lock.json', 'tsconfig.json', 'vite.config.ts', 'components.json'])
files.update(root / 'build' / name for name in ['appicon.png', 'windows/icon.ico', 'windows/info.json', 'windows/wails.exe.manifest'])
archive = release / f'sharelink-manager-{version}-source.zip'
with zipfile.ZipFile(archive, 'w', compression=zipfile.ZIP_DEFLATED, compresslevel=9) as output:
    for file in sorted(files):
        if not file.is_file():
            raise FileNotFoundError(file)
        relative = file.relative_to(root)
        if any(part in {'.qa', '.git', 'node_modules', 'release', 'webview', 'dist'} for part in relative.parts) or file.suffix in {'.db', '.sqlite', '.sqlite3', '.part', '.exe', '.pyc', '.log'} or file.name.startswith(('.env', 'ChatGPT-')):
            raise ValueError(f'Unexpected source archive input: {relative}')
        output.write(file, f'sharelink-manager-{version}-source/{relative.as_posix()}')
with zipfile.ZipFile(archive) as check:
    if check.testzip() is not None:
        raise ValueError('Source ZIP CRC check failed')
print(f'{archive.name}: {len(files)} files, {archive.stat().st_size} bytes')

artifacts = [release / 'sharelink-manager.exe', release / f'sharelink-manager-{version}-windows-x64.zip', archive]
if all(path.is_file() for path in artifacts):
    (release / 'SHA256SUMS.txt').write_text(''.join(hashlib.sha256(path.read_bytes()).hexdigest() + '  ' + path.name + '\n' for path in artifacts), encoding='utf-8')
