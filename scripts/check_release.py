"""Validate project versions, release inputs and the exact packaged artifacts."""
import argparse
import hashlib
import json
from pathlib import Path
import re
import zipfile

ROOT = Path(__file__).resolve().parent.parent
NAME = 'sharelink-manager'
VERSION_PATTERN = r'(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)\.(0|[1-9][0-9]*)'

def project_version(tag=''):
    config = json.loads((ROOT / 'wails.json').read_text(encoding='utf-8'))
    version = config['info']['productVersion']
    if not re.fullmatch(VERSION_PATTERN, version):
        raise ValueError('Project version must be X.Y.Z')
    if tag and (not re.fullmatch('v' + VERSION_PATTERN, tag) or tag != 'v' + version):
        raise ValueError('Release tag must match the project version: v' + version)
    assert config['name'] == config['outputfilename'] == config['info']['productName'] == NAME
    for filename in ['package.json', 'package-lock.json']:
        package = json.loads((ROOT / 'frontend' / filename).read_text(encoding='utf-8'))
        assert package['name'] == NAME and package['version'] == version, filename
        if filename == 'package-lock.json':
            assert package['packages']['']['name'] == NAME and package['packages']['']['version'] == version
    windows = json.loads((ROOT / 'build/windows/info.json').read_text(encoding='utf-8'))
    assert windows['fixed']['file_version'] == windows['fixed']['product_version'] == version + '.0'
    assert windows['info']['0409']['FileVersion'] == version + '.0'
    service = (ROOT / 'internal/library/service.go').read_text(encoding='utf-8')
    assert re.findall(r'Version:\s*"([0-9]+\.[0-9]+\.[0-9]+)"', service) == [version]
    assert (ROOT / 'go.mod').read_text(encoding='utf-8').startswith('module github.com/WenHe233/sharelink-manager\n')
    return version

def artifact_names(version):
    return [f'{NAME}.exe', f'{NAME}-{version}-windows-x64.zip', f'{NAME}-{version}-source.zip', 'SHA256SUMS.txt']

def verify_artifacts(directory, version):
    directory = Path(directory)
    expected = artifact_names(version)
    for name in expected:
        assert (directory / name).is_file(), 'Missing artifact: ' + name
    hashes = {}
    for line in (directory / 'SHA256SUMS.txt').read_text(encoding='utf-8-sig').splitlines():
        digest, name = line.split('  ', 1)
        assert re.fullmatch('[a-f0-9]{64}', digest) and name in expected[:3] and name not in hashes
        hashes[name] = digest
    assert set(hashes) == set(expected[:3])
    for name, digest in hashes.items():
        assert hashlib.sha256((directory / name).read_bytes()).hexdigest() == digest, 'Checksum mismatch: ' + name
    with zipfile.ZipFile(directory / expected[1]) as archive:
        assert archive.testzip() is None
        assert set(archive.namelist()) == {NAME + '.exe', '使用说明.txt', 'LICENSE', 'UPSTREAM.md', 'THIRD_PARTY_NOTICES.txt'}
        assert archive.read(NAME + '.exe') == (directory / expected[0]).read_bytes()
        assert archive.read('使用说明.txt').decode('utf-8').startswith(NAME + ' ' + version)
        assert archive.read('THIRD_PARTY_NOTICES.txt').decode('utf-8').startswith(NAME + ' ' + version)
    with zipfile.ZipFile(directory / expected[2]) as archive:
        assert archive.testzip() is None
        prefix = f'{NAME}-{version}-source/'
        mandatory = ['LICENSE', 'README.md', 'CHANGELOG.md', 'UPSTREAM.md', 'go.mod', 'go.sum', 'frontend/package-lock.json', 'scripts/build.ps1', '.github/workflows/release.yml']
        assert all(prefix + name in archive.namelist() for name in mandatory)
        for name in archive.namelist():
            path = Path(name)
            assert name.startswith(prefix) and '..' not in path.parts
            assert not set(path.parts) & {'.qa', '.git', 'node_modules', 'webview', 'dist', 'release', '__pycache__'}
            assert path.suffix not in {'.exe', '.db', '.sqlite', '.sqlite3', '.part', '.log', '.pyc'}
            assert not path.name.startswith(('.env', 'ChatGPT-'))
        packaged = json.loads(archive.read(prefix + 'wails.json'))
        assert packaged['info']['productVersion'] == version

def write_notes(destination, version):
    changelog = (ROOT / 'CHANGELOG.md').read_text(encoding='utf-8')
    match = re.search(r'^## ' + re.escape(version) + r'\s*\n(.*?)(?=^## |\Z)', changelog, re.M | re.S)
    if not match:
        raise ValueError('Missing changelog entry for ' + version)
    destination = Path(destination)
    destination.parent.mkdir(parents=True, exist_ok=True)
    destination.write_text(match.group(1).strip() + '\n\n下载 EXE 或便携 ZIP 后运行。源码包包含对应代码、许可证和构建脚本；文件校验值见 SHA256SUMS.txt。\n', encoding='utf-8')

if __name__ == '__main__':
    parser = argparse.ArgumentParser()
    parser.add_argument('--tag', default='')
    parser.add_argument('--artifacts', type=Path)
    parser.add_argument('--notes', type=Path)
    args = parser.parse_args()
    version = project_version(args.tag)
    if args.artifacts:
        verify_artifacts(args.artifacts, version)
    if args.notes:
        write_notes(args.notes, version)
    print('Validated ' + NAME + ' ' + version)
