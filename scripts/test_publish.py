import hashlib
import importlib.util
import json
import os
import re
import shutil
import subprocess
import sys
from pathlib import Path
import tempfile
import unittest
import zipfile

spec = importlib.util.spec_from_file_location('publish', Path(__file__).with_name('publish-downloads.py'))
publisher = importlib.util.module_from_spec(spec)
spec.loader.exec_module(publisher)


class PublishTests(unittest.TestCase):
    def setUp(self):
        self.tmp = tempfile.TemporaryDirectory()
        self.addCleanup(self.tmp.cleanup)
        self.root = Path(self.tmp.name)
        (self.root / 'releases').mkdir()
        (self.root / 'release-version').write_text('1.2.3\n')
        self.name = 'LinkLAN-Windows-x64-v1.2.3.zip'
        self.bundle = self.root / 'releases' / self.name
        with zipfile.ZipFile(self.bundle, 'w') as z:
            z.writestr('LinkLAN.exe', b'new-client')
        self.manifest = {'version': '1.2.3', 'url': '/downloads/' + self.name,
                         'sha256': hashlib.sha256(self.bundle.read_bytes()).hexdigest(),
                         'size': self.bundle.stat().st_size}
        self.write_manifest()

    def write_manifest(self):
        (self.root / 'releases' / 'latest.json').write_text(json.dumps(self.manifest))

    def test_publishes_current_binary_and_preserves_source_config(self):
        for name in ['.env', '.env.production', 'publisher.key', 'private.pem', 'profile.dpapi',
                     'desktop/LinkLAN.Desktop/bin/Release/LinkLAN.dll', 'desktop/LinkLAN.Desktop/obj/project.assets.json', '.secrets/admin-token', 'deploy/certs/server.key', 'backups/private.txt', 'compose.yml', '.env.example', 'main.go']:
            p = self.root / name
            p.parent.mkdir(parents=True, exist_ok=True)
            p.write_text(name)
        publisher.publish(self.root)
        publisher.publish(self.root)
        downloads = self.root / 'web' / 'downloads'
        self.assertEqual((downloads / self.name).read_bytes(), self.bundle.read_bytes())
        self.assertFalse((downloads / 'LinkLAN.exe').exists())
        with zipfile.ZipFile(downloads / 'LinkLAN-source-v1.2.3.zip') as z:
            self.assertEqual(set(z.namelist()), {'LinkLAN/release-version', 'LinkLAN/compose.yml',
                                               'LinkLAN/.env.example', 'LinkLAN/main.go'})

    def test_rejects_stale_or_corrupt_release_before_publishing(self):
        for key, value in [('version', '1.2.2'), ('url', '/other.zip'), ('sha256', '0' * 64), ('size', 1)]:
            with self.subTest(key=key):
                original = self.manifest[key]
                self.manifest[key] = value
                self.write_manifest()
                with self.assertRaises(ValueError):
                    publisher.publish(self.root)
                self.assertFalse((self.root / 'web').exists())
                self.manifest[key] = original

    @unittest.skipUnless(os.name == 'posix', 'Nginx bind mount permissions on Linux')
    def test_public_downloads_readable_with_private_build_umask(self):
        old = os.umask(0o077)
        try:
            web = self.root / 'web'
            web.mkdir()
            (web / 'index.html').write_text('LinkLAN')
            self.bundle.chmod(0o600)
            publisher.publish(self.root)
        finally:
            os.umask(old)
        for folder in (web, web / 'downloads'):
            self.assertTrue(folder.stat().st_mode & 0o001, folder)
        for item in [web / 'index.html', *(web / 'downloads').iterdir()]:
            self.assertTrue(item.stat().st_mode & 0o004, item)
        self.assertEqual(self.bundle.stat().st_mode & 0o777, 0o600)

    def test_site_downloads_match_current_release(self):
        root = Path(__file__).resolve().parent.parent
        version = (root / 'release-version').read_text().strip()
        for page in ('index.html', 'guide.html'):
            html = (root / 'web' / page).read_text()
            downloads = re.findall(r'href="/downloads/(LinkLAN-[^"]+\.zip)"', html)
            self.assertTrue(downloads, page)
            for name in downloads:
                self.assertTrue(name.endswith(f'-v{version}.zip'), (page, name))

    def test_update_preserves_site_compose_overrides(self):
        scripts = self.root / 'scripts'
        scripts.mkdir()
        package = scripts / 'package-update.py'
        shutil.copyfile(Path(__file__).with_name(package.name), package)
        overrides = {'compose.yml', 'compose.admin.yml', 'compose.api-8191.yml'}
        for name in overrides:
            (self.root / name).write_text('local settings')
        (self.root / 'main.go').write_text('package main')
        publisher.publish(self.root)
        subprocess.run([sys.executable, str(package)], check=True)
        with zipfile.ZipFile(self.root / 'web/downloads/LinkLAN-update-v1.2.3.zip') as archive:
            self.assertTrue(overrides.isdisjoint(archive.namelist()))
            self.assertIn('main.go', archive.namelist())
            self.assertIn('web/downloads/' + self.name, archive.namelist())


if __name__ == '__main__':
    unittest.main()
