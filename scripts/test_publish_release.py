"""Release regressions: draft lookup, recovery, and immutable published assets."""
import json
import unittest
from unittest.mock import patch

import publish_release as publish


COMMIT = 'a' * 40
REPO = 'example/project'
TAG = 'v1.0.0'
NAMES = publish.artifact_names('1.0.0')


class GitHubRelease:
    def __init__(self, exists=True, draft=True):
        self.exists = exists
        self.release = {
            'id': 123, 'tag_name': TAG, 'draft': draft, 'target_commitish': COMMIT,
            'html_url': f'https://github.com/{REPO}/releases/tag/{TAG}',
            'assets': [{'name': name, 'state': 'uploaded'} for name in NAMES],
        }
        self.mutations = []

    def __call__(self, *args, missing_ok=False):
        if args[:2] == ('release', 'view'):
            if not self.exists:
                assert missing_ok
                return None
            return json.dumps({'databaseId': 123})
        if args[0] == 'api':
            # GitHub does not expose a draft through releases/tags/{tag}.
            assert args[1] == f'repos/{REPO}/releases/123', args
            return json.dumps(self.release)
        if args[:2] == ('release', 'download'):
            return ''
        self.mutations.append(args)
        if args[:2] == ('release', 'create'):
            assert not self.exists and '--draft' in args
            self.exists = True
        elif args[:2] == ('release', 'edit'):
            if '--draft=false' in args:
                self.release['draft'] = False
        elif args[:2] != ('release', 'upload'):
            raise AssertionError(args)
        return ''


class ReleaseTests(unittest.TestCase):
    def run_publish(self, github, verify=None):
        with patch.object(publish, 'gh', github), \
             patch.object(publish, 'verify_artifacts', side_effect=verify), \
             patch.object(publish, 'project_version', return_value='1.0.0'), \
             patch.object(publish.subprocess, 'check_output', return_value=COMMIT), \
             patch.dict(publish.os.environ, {'GH_REPO': REPO}, clear=True), \
             patch('sys.argv', ['publish_release.py', '--tag', TAG, '--commit', COMMIT]):
            publish.main()

    def test_new_release_is_created_as_draft_and_published(self):
        github = GitHubRelease(exists=False)
        self.run_publish(github)
        self.assertEqual(github.mutations[0][:2], ('release', 'create'))
        self.assertFalse(github.release['draft'])

    def test_existing_draft_is_reused(self):
        github = GitHubRelease()
        self.run_publish(github)
        self.assertFalse(any(args[1] == 'create' for args in github.mutations))
        self.assertFalse(github.release['draft'])

    def test_verification_failure_keeps_draft(self):
        github = GitHubRelease()
        with self.assertRaisesRegex(ValueError, 'checksum mismatch'):
            self.run_publish(github, [None, ValueError('checksum mismatch')])
        self.assertTrue(github.release['draft'])

    def test_published_release_is_not_modified(self):
        github = GitHubRelease(draft=False)
        self.run_publish(github)
        self.assertEqual(github.mutations, [])

    def test_incomplete_published_release_is_not_modified(self):
        github = GitHubRelease(draft=False)
        github.release['assets'] = []
        with self.assertRaisesRegex(RuntimeError, 'refusing to overwrite'):
            self.run_publish(github)
        self.assertEqual(github.mutations, [])

    def test_draft_for_another_commit_is_not_modified(self):
        github = GitHubRelease()
        github.release['target_commitish'] = 'b' * 40
        with self.assertRaisesRegex(RuntimeError, 'different commit'):
            self.run_publish(github)
        self.assertEqual(github.mutations, [])


if __name__ == '__main__':
    unittest.main()
