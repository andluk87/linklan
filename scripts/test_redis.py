import importlib.util
from pathlib import Path
import unittest

spec = importlib.util.spec_from_file_location('migration', Path(__file__).with_name('migrate-redis.py'))
migration = importlib.util.module_from_spec(spec)
spec.loader.exec_module(migration)

COMPOSE = (Path(__file__).resolve().parents[1] / 'compose.yml').read_bytes()


class RedisMigrationTests(unittest.TestCase):
    def test_existing_install_converges_to_fresh_install(self):
        old = COMPOSE.replace(b'--appendonly, "no", --save, ""', b'--appendonly, "yes"')
        old = old.replace(b'tmpfs: [/data]', b'volumes: [redis-data:/data]')
        old = old.replace(b'  postgres-data: {}', b'  postgres-data: {}\n  redis-data: {}')
        old = old.replace(b'[CMD-SHELL, "redis-cli --raw ping | grep -qx PONG"]', b'[CMD, redis-cli, ping]')
        self.assertIn(b'--appendonly, "yes"', old)
        self.assertIn(b'volumes: [redis-data:/data]', old)
        self.assertIn(b'test: [CMD, redis-cli, ping]', old)
        for eol in (b'\n', b'\r\n'):
            with self.subTest(eol=eol):
                migrated = migration.patch(old.replace(b'\n', eol))
                self.assertEqual(migrated, COMPOSE.replace(b'\n', eol))
                self.assertEqual(migration.patch(migrated), migrated)
        with self.assertRaises(SystemExit):
            migration.patch(old.replace(b'redis-data:/data', b'./shared:/data'))

    def setUp(self):
        url = 'redis://:test@redis:6379/0'
        self.services = {s: {'environment': {'REDIS_URL': url}} for s in ('api', 'relay')}
        self.services['redis'] = {
            'environment': {'REDISCLI_AUTH': 'test'}, 'command': migration.NEW + ['--requirepass', 'test'],
            'image': migration.IMAGE, 'networks': {'backend': None}, 'tmpfs': ['/data'],
            'restart': 'unless-stopped', 'healthcheck': {'test': ['CMD-SHELL', migration.CHECK]},
        }
        self.model = {'name': 'demo', 'services': self.services}
        self.live = {s: {'Config': {'Env': ['REDIS_URL=' + url]}} for s in ('api', 'relay')}
        self.live['redis'] = {
            'Config': {'Image': migration.IMAGE, 'Cmd': migration.NEW + ['--requirepass', 'test'],
                       'Healthcheck': {'Test': ['CMD-SHELL', migration.CHECK]}},
            'HostConfig': {'PortBindings': {}, 'Tmpfs': {'/data': ''}, 'RestartPolicy': {'Name': 'unless-stopped'}},
            'State': {'Status': 'running'}, 'Mounts': [],
        }

    def test_tmpfs_must_not_hide_an_inherited_volume(self):
        self.assertTrue(migration.validate(self.model, self.live))
        self.live['redis']['Mounts'].append({'Type': 'volume', 'Destination': '/data', 'Name': 'demo_redis-data'})
        self.assertFalse(migration.validate(self.model, self.live))

    def test_mismatched_runtime_password_and_overrides_abort(self):
        self.live['relay']['Config']['Env'] = ['REDIS_URL=redis://:other@redis:6379/0']
        with self.assertRaises(SystemExit):
            migration.validate(self.model, self.live)
        self.live['relay'] = self.live['api']
        self.services['redis']['volumes'] = [{'target': '/data', 'source': 'custom'}]
        with self.assertRaises(SystemExit):
            migration.validate(self.model, self.live)
