"""Collect the license files distributed by the locked dependencies."""
import json
import pathlib
import subprocess

root = pathlib.Path(__file__).resolve().parent.parent
product_version = json.loads((root / 'wails.json').read_text(encoding='utf-8'))['info']['productVersion']
sections = [
    f"sharelink-manager {product_version} - Third-party notices\n",
    "sharelink-manager is an independent application and is not affiliated with MEGA.\n"
    "Protocol interoperability references: https://github.com/meganz/sdk and "
    "https://github.com/qgustavor/mega.\n"
    "The Windows package embeds Microsoft's official WebView2 bootstrapper through Wails. "
    "Microsoft WebView2 is licensed separately by Microsoft: "
    "https://developer.microsoft.com/microsoft-edge/webview2/\n",
]

def collect(label, folder):
    folder = pathlib.Path(folder)
    licenses = [p for p in folder.iterdir() if p.is_file() and p.name.lower().split('.')[0] in ('license', 'licence', 'copying', 'notice', 'copyright')]
    if not licenses:
        return
    sections.append('\n' + '=' * 72 + '\n' + label + '\n')
    for file in sorted(licenses):
        sections.append(file.name + '\n' + file.read_text(encoding='utf-8', errors='replace') + '\n')

raw = subprocess.check_output(['go', 'list', '-m', '-json', 'all'], cwd=root, text=True, encoding='utf-8')
decoder = json.JSONDecoder()
while raw.strip():
    module, index = decoder.raw_decode(raw.lstrip())
    raw = raw.lstrip()[index:]
    if module.get('Dir') and not module.get('Main'):
        collect(module['Path'] + ' ' + module.get('Version', ''), module['Dir'])

paths = subprocess.check_output(['npm.cmd', 'ls', '--omit=dev', '--all', '--parseable'], cwd=root / 'frontend', text=True, encoding='utf-8').splitlines()
for folder in sorted(set(paths)):
    package_file = pathlib.Path(folder) / 'package.json'
    if package_file.exists() and pathlib.Path(folder) != root / 'frontend':
        package = json.loads(package_file.read_text(encoding='utf-8'))
        collect(package['name'] + ' ' + package['version'], folder)

go_root = subprocess.check_output(['go', 'env', 'GOROOT'], text=True).strip()
collect('Go programming language and standard library', go_root)
reference = root / 'scripts' / 'licenses' / 'MEGAJS-LICENSE'
if reference.exists():
    sections.append('\n' + '=' * 72 + '\nMEGAJS protocol reference and interoperability test vector\n' + reference.read_text(encoding='utf-8'))
for label, filename in [('OpenList OneDrive Sharelink: 31ae0f5bc93e2a6d80a808ebc718a4235dfd24e2 (adapted; see UPSTREAM.md)', 'OpenList-LICENSE'), ('rclone v1.75.2 QuickXorHash (also retains its BSD Zero Clause notice in source)', 'rclone-LICENSE')]:
    sections.append('\n' + '=' * 72 + '\n' + label + '\n' + (root / 'scripts/licenses' / filename).read_text(encoding='utf-8'))
(root / 'THIRD_PARTY_NOTICES.txt').write_text('\n'.join(sections).rstrip() + '\n', encoding='utf-8')
