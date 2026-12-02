from __future__ import annotations

import argparse
import base64
from contextlib import contextmanager
import ctypes
from datetime import datetime, timezone
from hashlib import file_digest
import json
import os
from pathlib import Path
import re
import secrets
import shutil
import socket
import sqlite3
import struct
import subprocess
import sys
import time
import requests
import zlib


# Keep snapshots, session secrets and usable test codes outside the checkout.
import tempfile
HOME = Path(os.environ.get('NEW_API_ACCEPTANCE_DIR', str(Path(tempfile.gettempdir()) / 'new-api-acceptance'))).resolve()
HOME.mkdir(mode=0o700, parents=True, exist_ok=True)
BASELINE = HOME.parent / 'baseline' / 'gateway.exe'
ROLES = {'r1': 100, 'r2': 100, 'admin': 10, 'd1': 5, 'd2': 5, 'a': 1, 'b': 1}
PASSWORD_CHARS = 'abcdefghijklmnopqrstuvwxyzABCDEFGHIJKLMNOPQRSTUVWXYZ0123456789'
ACCOUNTS = {role: f'scn_{role}' for role in ROLES}
PLAN_TITLE = 'Scenario legacy pass'
LOTTERY_TITLE = 'Scenario closed draw'
OPEN_LOTTERY_TITLE = 'Scenario open draw'
R250 = '/api/redemption/'
PLANS = '/api/subscription/admin/plans'
DRAW = '/api/lottery/admin/plans'
SELF = '/api/user/self'
REDEEM = '/api/user/topup'
PREVIEW_HEADER = 'New-Api-User-Preview'
CODE_NAMES = {'old_subscription': 'scenario-sub-4321', 'old_quota': 'scenario-wallet-2345'}
ADMIN_RULES = {'lottery': {'read': False}}
D1_RULES = {'user': {'read': True}, 'lottery': {'read': True}}
D2_RULES = {'redemption': {'read': True}, 'subscription': {'read': True}}
SESSION_COOKIE = 'new_api_refresh'


class ScenarioError(Exception):
    pass


def now_utc():
    return datetime.now(timezone.utc).isoformat(timespec='seconds')


def json_file(path, data):
    path.write_text(json.dumps(data, ensure_ascii=False, indent=2) + '\n', encoding='utf-8')


def file_sha(path):
    with path.open('rb') as src:
        return file_digest(src, 'sha256').hexdigest()


def inside_home(path):
    path = Path(path).resolve()
    if not path.is_relative_to(HOME) or path == HOME:
        raise ScenarioError('写入路径必须位于场景目录之下')
    return path


class Evidence:
    def __init__(self, folder):
        self.folder = folder
        self.path = folder / 'checks.jsonl'
        self.count = 0
        self.failures = 0

    def check(self, label, ok, *, stop=True, **facts):
        self.count += 1
        self.failures += not ok
        entry = {'check': label, 'pass': bool(ok), **facts}
        with self.path.open('a', encoding='utf-8') as out:
            out.write(json.dumps(entry, ensure_ascii=False, separators=(',', ':')) + '\n')
        if not ok and stop:
            facts_text = json.dumps(facts, ensure_ascii=False)
            raise ScenarioError(f'{label} {facts_text}')
        return ok


SAFE_CODES = {
    'AUTH_INSUFFICIENT_PRIVILEGE', 'AUTH_NOT_LOGGED_IN', 'AUTH_SESSION_REVOKED',
    'AUTH_USER_PREVIEW_INVALID', 'AUTH_USER_PREVIEW_EXPIRED', 'AUTH_USER_DISABLED',
    'AUTH_USER_PREVIEW_FORBIDDEN', 'AUTH_ADMIN_PERMISSION_DENIED', 'AUTH_PERMISSION_DENIED',
    'AUTH_SESSION_MISMATCH', 'AUTH_REFRESH_TOKEN_INVALID', 'SECURITY_PROOF_REQUIRED',
}


def response_facts(status, body):
    if not isinstance(body, dict):
        return {'http': status, 'json': False}
    code = body.get('code')
    facts = {'http': status, 'success': body.get('success') is True}
    if isinstance(code, str) and code in SAFE_CODES:
        facts['code'] = code
    msg = body.get('message')
    if not isinstance(msg, str):
        return facts
    known_message_indicators = {
        '购买上限': 'purchase_limit', 'purchase limit': 'purchase_limit',
        '上限': 'limit', 'already': 'already', '已': 'already_or_state',
        'permission': 'permission', '权限': 'permission', '余额': 'balance',
        'compliance': 'compliance', '合规': 'compliance', '余额不足': 'insufficient_balance',
        '当前不可用': 'not_available', '参数错误': 'bad_parameter', 'invalid params': 'bad_parameter',
        'cannot be drawn': 'cannot_be_drawn', 'reward': 'reward_error',
        'not a': 'not_a', 'not found': 'not_found', 'not eligible': 'not_eligible',
        'registration': 'registration', '过期': 'expired', 'expired': 'expired',
        '二维码': 'qr_validation', 'database': 'database', '兑换失败': 'redeem_failed',
        'minimum': 'minimum', '数量不合法': 'invalid_amount',
    }
    reasons = sorted({value for key, value in known_message_indicators.items() if key in msg.lower()})
    if reasons:
        facts['reason_indicators'] = reasons
    return facts


class Session:
    def __init__(self, url, evidence, actor):
        self.url, self.ev, self.actor = url, evidence, actor
        self.client = requests.Session()
        self.client.trust_env = False
        self.cookies = self.client.cookies
        self.token = None
        self.uid = None
        self.sid = None

    def send(self, method, path, payload=None, more_headers=None):
        headers = {'Accept': 'application/json', 'Accept-Language': 'zh-CN',
                   'User-Agent': 'LocalGatewayScenario/1.0', 'Referer': self.url + '/'}
        if method not in {'GET', 'HEAD'}:
            headers['Origin'] = self.url
        if self.token:
            headers['Authorization'] = 'Bearer ' + self.token
        if self.uid:
            headers['New-Api-User'] = str(self.uid)
        if more_headers:
            headers.update(more_headers)
        data = None
        # Match browser calls to no-body actions (preview, claim, join, leave, logout).
        if payload is not None and not (payload == {} and method == 'POST'):
            data = json.dumps(payload).encode()
            headers['Content-Type'] = 'application/json'
        # Keep HTTP/1.1 connections alive as the dashboard does. The transport performs no retries.
        # A write whose response was lost must be reported, never silently submitted again.
        res = self.client.request(method, self.url + path, headers=headers, data=data,
                                  timeout=(5, 120), allow_redirects=False)
        with res:
            try:
                return res.status_code, res.json()
            except ValueError:
                return res.status_code, None

    def call(self, label, method, path, payload=None, *, expect='ok', headers=None, stop=True):
        status, body = self.send(method, path, payload, headers)
        good = isinstance(body, dict) and 200 <= status < 300 and body.get('success') is True
        if expect == 'denied':
            matched = isinstance(body, dict) and (status in {401, 403, 404} or (status in {200, 400, 409} and body.get('success') is False))
        elif isinstance(expect, int):
            matched = status == expect and isinstance(body, dict) and body.get('success') is False
        else:
            matched = good
        self.ev.check(label, matched, stop=stop, actor=self.actor, method=method,
                      # Redact caller-selected URL segments that may include order numbers.
                      route=re.sub(r'(/orders/)[^/]+(/(?:complete|expire))', r'\1{trade_no}\2', path),
                      phase='http', **response_facts(status, body))
        return body if isinstance(body, dict) else {}

    def login(self, password, expected_role=None):
        body = self.call(f'login {self.actor}', 'POST', '/api/user/login',
                         {'username': ACCOUNTS[self.actor], 'password': password})['data']
        user = body.get('user') or {}
        self.token, self.uid = body.get('access_token'), user.get('id')
        self.sid = (body.get('session') or {}).get('sid')
        cookie = any(item.name == SESSION_COOKIE for item in self.cookies)
        self.ev.check(f'login identity {self.actor}', isinstance(self.token, str) and bool(self.token) and
                      isinstance(self.uid, int) and cookie and
                      (expected_role is None or user.get('role') == expected_role),
                      actor=self.actor, role=user.get('role'), user_id=self.uid, refresh_cookie_present=cookie)
        return self

    def logout(self, *, confirm=True):
        opts = {'X-Auth-Session': self.sid} if self.sid else {}
        self.call(f'logout {self.actor}', 'POST', '/api/user/auth/logout', {}, headers=opts)
        if confirm:
            self.call(f'logged out session rejected {self.actor}', 'GET', SELF, expect=401)
        self.token = None


def account_sessions(url, evidence, private):
    return {role: Session(url, evidence, role).login(private['passwords'][role], expected)
            for role, expected in ROLES.items()}


def free_port():
    with socket.socket(socket.AF_INET, socket.SOCK_STREAM) as sock:
        sock.bind(('127.0.0.1', 0))
        return sock.getsockname()[1]


def child_environment(runtime, private, port):
    # Whitelist OS essentials. Inherited DSNs, proxies, GitHub credentials, and app config are excluded.
    names = {'SYSTEMROOT', 'WINDIR', 'PATH', 'SYSTEMDRIVE', 'PROGRAMFILES', 'PROGRAMFILES(X86)',
             'COMSPEC', 'PROCESSOR_ARCHITECTURE', 'NUMBER_OF_PROCESSORS', 'PATHEXT'}
    env = {name: value for name, value in os.environ.items() if name.upper() in names}
    temp = runtime / 'tmp'
    temp.mkdir(exist_ok=True)
    return {**env, 'TEMP': str(temp), 'TMP': str(temp), 'TMPDIR': str(temp),
            'LOCALAPPDATA': str(temp), 'APPDATA': str(temp), 'USERPROFILE': str(temp),
            'HOST': '127.0.0.1', 'PORT': str(port), 'SQLITE_PATH': (runtime / 'gateway.db').as_posix() + '?_pragma=busy_timeout(30000)&_pragma=journal_mode(WAL)&_pragma=synchronous(NORMAL)&_txlock=immediate',
            'SESSION_SECRET': private['session_secret'], 'CRYPTO_SECRET': private['crypto_secret'],
            'SESSION_COOKIE_SECURE': 'false', 'NODE_TYPE': 'master', 'GIN_MODE': 'release',
            'CRITICAL_RATE_LIMIT_ENABLE': 'false', 'SEARCH_RATE_LIMIT_ENABLE': 'false',
            'GLOBAL_API_RATE_LIMIT_ENABLE': 'false', 'GLOBAL_WEB_RATE_LIMIT_ENABLE': 'false',
            'GENERATE_DEFAULT_TOKEN': 'false', 'NO_PROXY': '127.0.0.1,localhost',
            'HTTP_PROXY': 'http://127.0.0.1:1', 'HTTPS_PROXY': 'http://127.0.0.1:1',
            'SHUTDOWN_TIMEOUT_SECONDS': '10'}


def send_console_interrupt(pid):
    kernel = ctypes.WinDLL('kernel32', use_last_error=True)
    kernel.FreeConsole()
    if not kernel.AttachConsole(int(pid)):
        return 1
    try:
        ids = (ctypes.c_ulong * 8)()
        count = kernel.GetConsoleProcessList(ids, 8)
        if count != 2 or set(ids[:count]) != {int(pid), os.getpid()}:
            return 3
        kernel.SetConsoleCtrlHandler(None, True)
        if not kernel.GenerateConsoleCtrlEvent(0, 0):  # CTRL_C_EVENT, isolated console only
            return 2
        time.sleep(0.5)
        return 0
    finally:
        kernel.FreeConsole()


def close_gateway(proc, env):
    if proc.poll() is not None:
        return 'already_exited', proc.returncode
    try:
        helper = subprocess.run([sys.executable, '-B', str(Path(__file__).resolve()), '__interrupt__', str(proc.pid)],
                                cwd=HOME, env=env, creationflags=subprocess.CREATE_NO_WINDOW,
                                stdin=subprocess.DEVNULL, stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL,
                                timeout=20, check=False)
        if helper.returncode == 0:
            return 'ctrl_c', proc.wait(timeout=20)
    except (subprocess.TimeoutExpired, OSError):
        pass
    if proc.poll() is None:
        proc.terminate()
    return 'terminated_then_sqlite_check', proc.wait(timeout=30)


@contextmanager
def gateway(exe, runtime, private, evidence, port=None, *, record_relay_errors=False):
    runtime = inside_home(runtime)
    runtime.mkdir(exist_ok=True)
    logs = runtime / 'logs'
    logs.mkdir(exist_ok=True)
    if port is None:
        port = free_port()
    env = child_environment(runtime, private, port)
    if record_relay_errors:
        env['ERROR_LOG_ENABLED'] = 'true'
    url = f'http://127.0.0.1:{port}'
    startup = subprocess.STARTUPINFO()
    startup.dwFlags |= subprocess.STARTF_USESHOWWINDOW
    startup.wShowWindow = subprocess.SW_HIDE
    # One new console per instance allows targeting a graceful shutdown without affecting another app.
    with (runtime / 'gateway.log').open('wb') as log:
        proc = subprocess.Popen([str(exe), '--log-dir', str(logs)], cwd=runtime, env=env,
                                stdin=subprocess.DEVNULL, stdout=log, stderr=subprocess.STDOUT,
                                startupinfo=startup, creationflags=subprocess.CREATE_NEW_CONSOLE)
        ready = False
        try:
            probe = Session(url, evidence, 'anonymous')
            wait_started = time.monotonic()
            deadline = wait_started + 300
            while time.monotonic() < deadline and proc.poll() is None:
                try:
                    status, body = probe.send('GET', '/api/setup')
                    ready = (status == 200 and isinstance(body, dict) and body.get('success') is True
                             and isinstance(body.get('data'), dict) and isinstance(body['data'].get('status'), bool))
                    if ready:
                        break
                except (OSError, TimeoutError):
                    pass
                time.sleep(0.15)
            evidence.check('gateway started', ready, loopback_port=port, ready_wait_seconds=round(time.monotonic()-wait_started, 2))
            yield url
        finally:
            mode, exit_code = close_gateway(proc, env)
            evidence.check('gateway process stopped', proc.poll() is not None, shutdown=mode, exit_code=exit_code)


@contextmanager
def db_connection(path, *, write=False):
    uri = path.resolve().as_uri() + ('?mode=rw' if write else '?mode=ro')
    conn = sqlite3.connect(uri, uri=True)
    conn.row_factory = sqlite3.Row
    try:
        with conn:
            yield conn
    finally:
        conn.close()


def copy_closed_database(src, dest):
    dest = inside_home(dest)
    if dest.exists():
        raise ScenarioError('目标数据库已存在')
    journal = [Path(str(src) + suffix) for suffix in ('-wal', '-shm', '-journal')]
    if any(path.is_file() and path.stat().st_size for path in journal):
        raise ScenarioError('源库存在 SQLite sidecar，拒绝简单复制')
    shutil.copyfile(src, dest)
    return file_sha(dest)


def prepare_closed_db(path, evidence):
    with db_connection(path, write=True) as conn:
        res = tuple(conn.execute('PRAGMA wal_checkpoint(TRUNCATE)').fetchone())
        health = [row[0] for row in conn.execute('PRAGMA integrity_check')]
        check_version = conn.execute('SELECT sqlite_version()').fetchone()[0]
    evidence.check('SQLite database closed and checked', res[0] == 0 and health == ['ok'],
                   checkpoint=list(res), integrity_ok=health == ['ok'], sqlite_reader_version=check_version)


def two_legacy_fixture_adjustments(path, evidence):
    with db_connection(path, write=True) as conn:
        r2 = conn.execute('UPDATE users SET role=100 WHERE username=? AND role=1', (ACCOUNTS['r2'],)).rowcount
        a = conn.execute('UPDATE users SET aff_code=NULL WHERE username=? AND role=1 AND aff_code IS NOT NULL',
                         (ACCOUNTS['a'],)).rowcount
        flags = conn.execute("SELECT count(*) FROM users WHERE role=100 AND status=1").fetchone()[0]
    evidence.check('offline legacy fixtures applied', (r2, a, flags) == (1, 1, 2),
                   second_root_rows=r2, blank_invite_rows=a, enabled_roots=flags)


def synthetic_payment_image():
    # A valid 256x256 PNG accepted by the app. It deliberately carries no payment information.
    def chunk(tag, data):
        return struct.pack('>I', len(data)) + tag + data + struct.pack('>I', zlib.crc32(tag + data))

    width = 256
    rows = b''.join(b'\0' + bytes(32 if (x//16+y//16) % 2 else 235 for x in range(width)) for y in range(width))
    png = (b'\x89PNG\r\n\x1a\n' + chunk(b'IHDR', struct.pack('>IIBBBBB', width, width, 8, 0, 0, 0, 0))
           + chunk(b'IDAT', zlib.compress(rows)) + chunk(b'IEND', b''))
    return 'data:image/png;base64,' + base64.b64encode(png).decode('ascii')


def list_items(data):
    if isinstance(data, dict):
        return data.get('items') or []
    return data or []


def get_data(actor, label, path):
    return actor.call(label, 'GET', path).get('data')


def status_option(actor, key, value):
    actor.call('configure ' + key, 'PUT', '/api/option/', {'key': key, 'value': value})


def plan_body(amount):
    return {'plan': {'title': PLAN_TITLE, 'price_amount': 0.01, 'currency': 'USD',
                     'duration_unit': 'day', 'duration_value': 3 if amount == 4321 else 7,
                     'enabled': True, 'allow_balance_pay': True, 'total_amount': amount,
                     'max_purchase_per_user': 1, 'quota_reset_period': 'never'}}


def lottery_base(title, ids, prizes):
    now = int(time.time())
    return {'title': title, 'description': 'Synthetic acceptance fixture', 'status': 'open',
            'eligibility_mode': 'users', 'max_participants': 8, 'registration_start_time': now - 30,
            'draw_time': now + 14 * 86400, 'user_ids': ids, 'prizes': prizes}


def initial_accounts(exe, runtime, private, ev, port):
    with gateway(exe, runtime, private, ev, port) as url:
        guest = Session(url, ev, 'anonymous')
        setup = get_data(guest, 'fresh setup status', '/api/setup')
        ev.check('fresh setup requires initialization', setup.get('status') is False and setup.get('database_type') == 'sqlite',
                 initialized=setup.get('status'), database_type=setup.get('database_type'))
        password = private['passwords']['r1']
        guest.call('initialize root via setup', 'POST', '/api/setup',
                   {'username': ACCOUNTS['r1'], 'password': password, 'confirmPassword': password,
                    'SelfUseModeEnabled': False, 'DemoSiteEnabled': False})
        root = Session(url, ev, 'r1').login(password, 100)
        root.call('create ordinary account for second Root fixture', 'POST', '/api/user/',
                  {'username': ACCOUNTS['r2'], 'password': private['passwords']['r2'], 'role': 1})
        for role, matrix in {'admin': ADMIN_RULES, 'd1': D1_RULES, 'd2': D2_RULES}.items():
            root.call(f'create {role} with actual permission configuration', 'POST', '/api/user/',
                      {'username': ACCOUNTS[role], 'password': private['passwords'][role], 'role': ROLES[role],
                       'admin_permissions': matrix})
        for role in ('a', 'b'):
            guest.call(f'self register {role}', 'POST', '/api/user/register',
                       {'username': ACCOUNTS[role], 'password': private['passwords'][role], 'aff_code': ''})
        root.logout()
    two_legacy_fixture_adjustments(runtime / 'gateway.db', ev)


def seed_business(exe, runtime, private, ev, port):
    with gateway(exe, runtime, private, ev, port) as url:
        acc = account_sessions(url, ev, private)
        root, a, b = acc['r1'], acc['a'], acc['b']
        root.call('confirm payment compliance for isolated test', 'POST', '/api/option/payment_compliance', {'confirmed': True})
        plan = root.call('create 3-day 4321 subscription plan', 'POST', PLANS, plan_body(4321))['data']
        pid = plan['id']
        root.call('credit user A wallet for limit setup', 'POST', '/api/user/manage',
                  {'id': a.uid, 'action': 'add_quota', 'value': 50000, 'mode': 'add'})
        a.call('purchase original plan once through balance', 'POST', '/api/subscription/balance/pay', {'plan_id': pid})
        keys = root.call('issue subscription codes from original plan', 'POST', R250,
                         {'name': CODE_NAMES['old_subscription'], 'count': 2, 'reward_type': 'subscription',
                          'subscription_plan_id': pid, 'source_ref': 'scenario-original-plan'})['data']
        ev.check('two independent old subscription codes issued', len(keys) == 2 and keys[0] != keys[1], count=len(keys))
        root.call('issue original quota code', 'POST', R250,
                  {'name': CODE_NAMES['old_quota'], 'count': 1, 'quota': 2345, 'reward_type': 'quota'})
        root.call('change live subscription plan to 7 days and 9999', 'PUT', f'{PLANS}/{pid}', plan_body(9999))
        a.call('second purchase denied at purchase limit before upgrade', 'POST',
               '/api/subscription/balance/pay', {'plan_id': pid}, expect='denied')
        pay_config = {'enabled': True, 'qr_code_image': synthetic_payment_image(), 'expires_at': 0,
                      'instructions': 'Synthetic receipt only. Do not transfer real funds.'}
        root.call('configure manual WeChat on isolated instance', 'PUT', '/api/option/manual-wechat-payment', pay_config)
        info = get_data(b, 'discover manual WeChat from wallet', '/api/user/manual-wechat/info')
        ev.check('manual WeChat option exposed', info.get('enabled') is True, enabled=info.get('enabled'))
        topup = b.call('create pending manual WeChat wallet order', 'POST', '/api/user/manual-wechat/pay',
                       {'amount': 10})['data']
        same = b.call('same pending wallet order reused', 'POST', '/api/user/manual-wechat/pay', {'amount': 10})['data']
        ev.check('manual wallet order stays pending and reused', topup.get('status') == 'pending' and
                 same.get('reused') is True and topup.get('trade_no') == same.get('trade_no'),
                 status=topup.get('status'), matched_order=topup.get('trade_no') == same.get('trade_no'))
        sale = b.call('create pending manual WeChat subscription order', 'POST', '/api/subscription/manual-wechat/pay',
                      {'plan_id': pid})['data']
        ev.check('manual subscription order pending', sale.get('status') == 'pending', status=sale.get('status'))
        prizes = [{'name': 'Scenario claim prize', 'quantity': 1, 'reward_type': 'quota', 'quota': 3456,
                   'fulfillment_mode': 'self_claim', 'claim_expire_seconds': 14 * 86400},
                  {'name': 'Scenario code prize', 'quantity': 1, 'reward_type': 'quota', 'quota': 4567,
                   'fulfillment_mode': 'redemption_code', 'claim_expire_seconds': 14 * 86400}]
        lottery = root.call('create restricted lottery through management', 'POST', DRAW,
                            lottery_base(LOTTERY_TITLE, [a.uid, b.uid], prizes))['data']['id']
        for member in (a, b):
            member.call(f'{member.actor} joins closed-draw fixture', 'POST', f'/api/lottery/{lottery}/join', {})
        entries = get_data(root, 'list both prizes for configured assignment', f'{DRAW}/{lottery}/prizes')
        for member, prize in zip((a, b), entries, strict=True):
            root.call(f'configure preset prize for {member.actor}', 'PUT', f'{DRAW}/{lottery}/participants',
                      {'user_id': member.uid, 'preset_prize_id': prize['id']})
        root.call('draw two prizes with management audit reason', 'POST', f'{DRAW}/{lottery}/draw',
                  {'reason': 'Synthetic acceptance scenario'} )
        open_lottery = root.call('leave second eligible activity open across upgrade', 'POST', DRAW,
                                 lottery_base(OPEN_LOTTERY_TITLE, [a.uid], [prizes[0]]))['data']['id']
        a.call('A joins the still-open activity', 'POST', f'/api/lottery/{open_lottery}/join', {})
        b.call('B is not eligible for the still-open activity', 'GET',
               f'/api/lottery/plans/{open_lottery}', expect='denied')
        for actor in acc.values():
            actor.logout()


def secret_setup(directory):
    folder = directory / 'private'
    folder.mkdir()
    private = {'passwords': {role: 'Scn!7a' + ''.join(secrets.choice(PASSWORD_CHARS) for _ in range(22))
                             for role in ROLES},
               'session_secret': secrets.token_hex(48), 'crypto_secret': secrets.token_hex(48)}
    json_file(folder / 'credentials.json', private)
    return private


def collect_state(path):
    """Read only projected SQLite fields. Raw codes, credentials, and log text stay inside the database."""
    def query(conn, sql):
        return [dict(row) for row in conn.execute(sql)]

    with db_connection(path) as conn:
        users = query(conn, '''SELECT id, username, role, quota, used_quota, aff_count,
                CASE WHEN coalesce(aff_code,'')='' THEN 1 ELSE 0 END AS invite_blank
                FROM users WHERE username LIKE 'scn_%' ORDER BY id''')
        plan = query(conn, '''SELECT id,title,total_amount,duration_unit,duration_value,max_purchase_per_user
                FROM subscription_plans WHERE title='Scenario legacy pass' ORDER BY id''')
        subscriptions = query(conn, '''SELECT id,user_id,plan_id,amount_total,amount_used,status,source,
                end_time-start_time AS duration_seconds FROM user_subscriptions ORDER BY id''')
        redemptions = query(conn, '''SELECT id,name,quota,reward_type,subscription_plan_id,status,used_user_id,
                CASE WHEN json_valid(subscription_snapshot) THEN json_extract(subscription_snapshot,'$.total_amount') END AS snapshot_amount,
                CASE WHEN json_valid(subscription_snapshot) THEN json_extract(subscription_snapshot,'$.duration_unit') END AS snapshot_unit,
                CASE WHEN json_valid(subscription_snapshot) THEN json_extract(subscription_snapshot,'$.duration_value') END AS snapshot_duration
                FROM redemptions ORDER BY id''')
        lottery = query(conn, '''SELECT id,title,status,eligibility_mode FROM lottery_plans ORDER BY id''')
        results = query(conn, '''SELECT id,plan_id,user_id,reward_type,quota,fulfillment_mode,fulfillment_status,
                CASE WHEN coalesce(redemption_code,'')='' THEN 0 ELSE 1 END AS code_present
                FROM lottery_results ORDER BY id''')
        participants = query(conn, '''SELECT plan_id,user_id,status,preset_prize_id
                FROM lottery_participants ORDER BY plan_id,user_id''')
        runs = query(conn, 'SELECT id,plan_id,trigger,status,participant_count FROM lottery_draw_runs ORDER BY id')
        notifications = query(conn, '''SELECT user_id,plan_id,type,count(*) AS count FROM lottery_notifications
                GROUP BY user_id,plan_id,type ORDER BY user_id,plan_id,type''')
        topups = query(conn, '''SELECT id,user_id,amount,money,status,payment_method
                FROM top_ups ORDER BY id''')
        orders = query(conn, '''SELECT id,user_id,plan_id,money,status,payment_method
                FROM subscription_orders ORDER BY id''')
        policy = query(conn, '''SELECT v0 AS subject,v1 AS resource,v2 AS action,v3 AS effect FROM casbin_rule
                WHERE ptype='p' AND v0 LIKE 'user:%' ORDER BY v0,v1,v2,v3''')
        return dict(users=users, plan=plan, subscriptions=subscriptions, redemptions=redemptions,
                    lottery=lottery, results=results, participants=participants, draws=runs,
                    notifications=notifications, topups=topups, subscription_orders=orders, policy=policy)


def private_business_keys(path, state):
    uids = {row['username']: row['id'] for row in state['users']}
    with db_connection(path) as conn:
        keys = {label: [row[0] for row in conn.execute('SELECT "key" FROM redemptions WHERE name=? ORDER BY id', (name,))]
                for label, name in CODE_NAMES.items()}
        topup = conn.execute("SELECT trade_no FROM top_ups WHERE user_id=? AND status='pending' ORDER BY id LIMIT 1",
                             (uids[ACCOUNTS['b']],)).fetchone()
        order = conn.execute("SELECT trade_no FROM subscription_orders WHERE user_id=? AND status='pending' ORDER BY id LIMIT 1",
                             (uids[ACCOUNTS['b']],)).fetchone()
        keys['wallet_order'] = topup[0] if topup else None
        keys['subscription_order'] = order[0] if order else None
    return keys


def seed_snapshot(exe, run_dir, port):
    run_dir.mkdir()
    evidence = Evidence(run_dir)
    started = now_utc()
    private = secret_setup(run_dir)
    runtime = run_dir / 'private' / 'seed-runtime'
    result = {'stage': 'seed', 'binary': str(exe), 'binary_sha256': file_sha(exe), 'started_utc': started}
    try:
        initial_accounts(exe, runtime, private, evidence, port)
        seed_business(exe, runtime, private, evidence, port)
        from seal import seal
        result['closed_databases'] = seal(run_dir, exe, evidence)
        result['ready'] = True
    finally:
        result.update({'checks': evidence.count, 'failures': evidence.failures, 'ended_utc': now_utc()})
        json_file(run_dir / 'seed-summary.json', result)
    print(f'closed same-source snapshots ready; HTTP/SQLite checks={evidence.count}; failures={evidence.failures}')


def main():
    if len(sys.argv) == 3 and sys.argv[1] == '__interrupt__':
        return send_console_interrupt(int(sys.argv[2]))
    parser = argparse.ArgumentParser(description='Local gateway HTTP/browser acceptance against a closed SQLite copy.')
    sub = parser.add_subparsers(dest='mode', required=True)
    seed = sub.add_parser('seed')
    seed.add_argument('--exe', type=Path, default=BASELINE)
    seed.add_argument('--name', required=True, help='Use a new output folder under the scenario directory')
    seed.add_argument('--port', type=int)
    opts = parser.parse_args()
    try:
        exe = opts.exe.resolve(strict=True)
        seed_snapshot(exe, inside_home(HOME / opts.name), opts.port)
        return 0
    except (ScenarioError, sqlite3.Error, OSError, ValueError, KeyError, AttributeError, TypeError) as exc:
        # Never print arbitrary HTTP bodies, raw command lines, cookies, or fixture credentials.
        if isinstance(exc, ScenarioError):
            print(str(exc), file=sys.stderr)
        else:
            print(type(exc).__name__ + ' in scenario; inspect isolated evidence and runtime logs', file=sys.stderr)
        return 1


if __name__ == '__main__':
    raise SystemExit(main())
