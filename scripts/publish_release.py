"""Publish only verified Actions artifacts. Existing public releases are immutable here."""
import argparse
import json
import os
from pathlib import Path
import re
import subprocess
import tempfile
from check_release import ROOT, artifact_names, project_version, verify_artifacts

def gh(*args, missing_ok=False):
    result = subprocess.run(['gh', *args], text=True, encoding='utf-8', capture_output=True)
    if result.returncode:
        if missing_ok and ('HTTP 404' in result.stderr or 'release not found' in result.stderr.lower()):
            return None
        raise RuntimeError(result.stderr.strip())
    return result.stdout

def find_release(repo, tag):
    # The REST tag endpoint omits drafts. gh also resolves their pending tags.
    selected = gh('release', 'view', tag, '--repo', repo, '--json', 'databaseId', missing_ok=True)
    if selected is None:
        return None
    release_id = json.loads(selected)['databaseId']
    if type(release_id) is not int or release_id <= 0:
        raise ValueError('Invalid release ID')
    release = json.loads(gh('api', f'repos/{repo}/releases/{release_id}'))
    if release['tag_name'] != tag:
        raise RuntimeError('Release tag changed during lookup')
    return release

def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--tag', required=True)
    parser.add_argument('--commit', required=True)
    args = parser.parse_args()
    version = project_version(args.tag)
    repo = os.environ['GH_REPO']
    if not re.fullmatch(r'[A-Za-z0-9_.-]+/[A-Za-z0-9_.-]+', repo) or not re.fullmatch('[a-f0-9]{40}', args.commit):
        raise ValueError('Invalid repository or commit')
    tagged = subprocess.check_output(['git', 'rev-parse', f'refs/tags/{args.tag}^{{commit}}'], text=True).strip()
    head = subprocess.check_output(['git', 'rev-parse', 'HEAD'], text=True).strip()
    if tagged != args.commit or head != args.commit:
        raise ValueError('Checkout, tag and build commit must match')
    release_dir = ROOT / 'release'
    verify_artifacts(release_dir, version)
    names = artifact_names(version)
    release = find_release(repo, args.tag)
    if release and not release['draft']:
        if not set(names).issubset({asset['name'] for asset in release['assets']}):
            raise RuntimeError('Published release is incomplete; refusing to overwrite it')
        print('Already published; assets retained: ' + release['html_url'])
        return
    if release and release['target_commitish'] != args.commit:
        raise RuntimeError('Existing draft targets a different commit')
    notes = str(release_dir / 'RELEASE_NOTES.md')
    if not release:
        gh('release', 'create', args.tag, '--repo', repo, '--verify-tag', '--target', args.commit, '--draft', '--title', 'sharelink-manager ' + args.tag, '--notes-file', notes)
    else:
        gh('release', 'edit', args.tag, '--repo', repo, '--title', 'sharelink-manager ' + args.tag, '--notes-file', notes)
    gh('release', 'upload', args.tag, *[str(release_dir / name) for name in names], '--repo', repo, '--clobber')
    uploaded = find_release(repo, args.tag)
    if not set(names).issubset({asset['name'] for asset in uploaded['assets'] if asset['state'] == 'uploaded'}):
        raise RuntimeError('Draft assets are not complete')
    with tempfile.TemporaryDirectory(prefix='sharelink-release-check-') as temporary:
        command = ['release', 'download', args.tag, '--repo', repo, '--dir', temporary]
        for name in names:
            command += ['--pattern', name]
        gh(*command)
        verify_artifacts(temporary, version)
    gh('release', 'edit', args.tag, '--repo', repo, '--draft=false', '--latest')
    published = find_release(repo, args.tag)
    if published['draft']:
        raise RuntimeError('Release remains a draft')
    url = published['html_url']
    print('Published: ' + url)
    if os.environ.get('GITHUB_STEP_SUMMARY'):
        with open(os.environ['GITHUB_STEP_SUMMARY'], 'a', encoding='utf-8') as output:
            output.write(f'Published [sharelink-manager {args.tag}]({url})\n')

if __name__ == '__main__':
    main()
