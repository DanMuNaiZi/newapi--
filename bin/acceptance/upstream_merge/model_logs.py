"""Generate mapped relay logs with the old executable, then inspect sealed copies in Chromium."""

import argparse
from contextlib import contextmanager
from http.server import BaseHTTPRequestHandler, ThreadingHTTPServer
import json
from pathlib import Path
import secrets
import shutil
import threading
import time

import requests

import scenario as s
from replay import apply_permissions


REQUESTED = 'acceptance-request-A'
UPSTREAM = 'acceptance-provider-B'
LEGACY_ID = 'acceptance-historical-flat-model'


@contextmanager
def controlled_channel():
    received = []

    class Handler(BaseHTTPRequestHandler):
        def log_message(self, *_args):
            pass

        def do_POST(self):
            if self.path != '/v1/chat/completions':
                self.send_error(404)
                return
            request = json.loads(self.rfile.read(int(self.headers['Content-Length'])))
            received.append(request['model'])
            if request['messages'][0]['content'] == 'return the fixture error':
                status = 400
                data = {'error': {'type': 'invalid_request_error', 'code': 'fixture_error',
                                  'message': 'Fixture rejected model ' + UPSTREAM}}
            else:
                status = 200
                data = {'id': 'chatcmpl-fixture', 'object': 'chat.completion', 'created': int(time.time()),
                        'model': UPSTREAM, 'choices': [{'index': 0, 'finish_reason': 'stop',
                        'message': {'role': 'assistant', 'content': 'ok'}}],
                        'usage': {'prompt_tokens': 5, 'completion_tokens': 2, 'total_tokens': 7}}
            body = json.dumps(data).encode('utf-8')
            self.send_response(status)
            self.send_header('Content-Type', 'application/json')
            self.send_header('Content-Length', str(len(body)))
            self.end_headers()
            self.wfile.write(body)

    with ThreadingHTTPServer(('127.0.0.1', 0), Handler) as server:
        worker = threading.Thread(target=server.serve_forever, daemon=True)
        worker.start()
        try:
            yield 'http://127.0.0.1:' + str(server.server_port), received
        finally:
            server.shutdown()
            worker.join()


def seed(fixture, folder, baseline_exe):
    folder.mkdir()
    private_dir = folder / 'private'
    private_dir.mkdir()
    runtime = private_dir / 'runtime'
    runtime.mkdir()
    source = fixture / 'baseline-input.sqlite'
    database = runtime / 'gateway.db'
    ev = s.Evidence(folder)
    source_digest = s.copy_closed_database(source, database)
    manifest = json.loads((fixture / 'snapshot-ready.json').read_text(encoding='utf-8-sig'))
    ev.check('original model scenario input matches sealed legacy fixture',
             manifest['closed_databases'][source.name] == source_digest)
    shutil.copyfile(fixture / 'private/credentials.json', private_dir / 'credentials.json')
    credentials = json.loads((private_dir / 'credentials.json').read_text(encoding='utf-8-sig'))
    with controlled_channel() as (upstream_url, received), s.gateway(
        baseline_exe, runtime, credentials, ev, record_relay_errors=True
    ) as origin:
        root = s.Session(origin, ev, 'r1').login(credentials['passwords']['r1'], 100)
        a = s.Session(origin, ev, 'a').login(credentials['passwords']['a'], 1)
        for role, can_view in [('d1', False), ('d2', True)]:
            actor = s.Session(origin, ev, role).login(credentials['passwords'][role], 5)
            apply_permissions(root, actor, {'usage_log': {'read': True, 'actual_model_view': can_view}},
                              'baseline log grants ' + role, password=credentials['passwords']['r1'],
                              require_proof=False)
            actor.logout()
        s.status_option(root, 'ModelRatio', json.dumps({REQUESTED: 1}))
        root.call('add controlled mapped channel', 'POST', '/api/channel/', {
            'mode': 'single', 'channel': {'type': 1, 'name': 'Acceptance upstream',
            'group': 'default', 'status': 1, 'base_url': upstream_url,
            'key': secrets.token_hex(24), 'models': REQUESTED,
            'model_mapping': json.dumps({REQUESTED: UPSTREAM})}})
        a.call('create user relay key', 'POST', '/api/token/', {
            'name': 'model-visibility-fixture', 'unlimited_quota': True, 'expired_time': -1})
        tokens = s.list_items(s.get_data(a, 'list own relay keys', '/api/token/'))
        token_id = next(token['id'] for token in tokens if token['name'] == 'model-visibility-fixture')
        key = a.call('read own relay key', 'POST', f'/api/token/{token_id}/key')['data']['key']
        a.logout()
        root.logout()
        with requests.Session() as relay:
            relay.trust_env = False
            for message, expected in [('return the fixture success', 200), ('return the fixture error', 400)]:
                result = relay.post(origin + '/v1/chat/completions', headers={'Authorization': 'Bearer sk-' + key},
                    json={'model': REQUESTED, 'messages': [{'role': 'user', 'content': message}]}, timeout=40)
                ev.check('old relay returned the controlled result', result.status_code == 200 if expected == 200
                         else result.status_code >= 400, expected_success=expected == 200, http=result.status_code)
                if expected == 400:
                    ev.check('client error hides private upstream model', UPSTREAM not in result.text)
        ev.check('controlled upstream saw mapped model for success and failure',
                 received == [UPSTREAM, UPSTREAM], observed_models=received)
    with s.db_connection(database, write=True) as conn:
        records = conn.execute('SELECT request_id, type, other FROM logs WHERE model_name=? AND type IN (2,5)',
                               (REQUESTED,)).fetchall()
        ev.check('old binary persisted mapped success and failure', sorted(r['type'] for r in records) == [2, 5]
                 and all(UPSTREAM in r['other'] for r in records))
        samples = {str(r['type']): r['request_id'] for r in records}
        # The old flat JSON layout predates this baseline. Keep an explicitly marked
        # historical copy alongside the two records produced by the real relay.
        flat = json.dumps({'request_model_name': REQUESTED, 'upstream_model_name': UPSTREAM,
                           'is_model_mapped': True, 'content_parts': [{'key': 'Model {{model}}',
                           'params': {'model': UPSTREAM}}]})
        conn.execute('INSERT INTO logs (user_id,username,created_at,type,model_name,content,channel_id,'
                     'request_id,other) SELECT user_id,username,created_at,type,model_name,?,channel_id,?,? '
                     'FROM logs WHERE request_id=?', ('Historical mapping', LEGACY_ID, flat, samples['2']))
        samples['legacy'] = LEGACY_ID
    s.prepare_closed_db(database, ev)
    hashes = {}
    for kind in ('baseline', 'upgrade'):
        copy = folder / (kind + '-input.sqlite')
        hashes[copy.name] = s.copy_closed_database(database, copy)
    ev.check('both versions receive identical mapped logs', len(set(hashes.values())) == 1)
    s.json_file(folder / 'snapshot-ready.json', {'closed_databases': hashes, 'source_sha256': source_digest,
                'baseline_binary_sha256': s.file_sha(baseline_exe), 'samples': samples})
    print(json.dumps({'checks': ev.count, 'failures': ev.failures, 'samples': list(samples)}))


def inspect_page(page, origin, role, allowed, samples, ev, *, self_scope=False):
    from browser_scenario import local_path

    path = '/api/log/self' if role == 'a' or self_scope else '/api/log'
    with page.expect_response(lambda r: local_path(r.url) == path and r.status == 200) as listed:
        page.goto(origin + '/usage-logs/common?model=' + REQUESTED, wait_until='domcontentloaded')
    body = listed.value.json()
    items = s.list_items(body.get('data'))
    rows = {row['request_id']: row for row in items if row.get('request_id') in samples.values()}
    if self_scope:
        ev.check('explicit read denial returns the administrator to their own records',
                 body.get('success') is True and not rows, actor=role, source=path)
        return
    ev.check('normal log page listed all three sealed records', body.get('success') is True and
             set(rows) == set(samples.values()), actor=role, source=path, records=len(rows))
    for label, request_id in samples.items():
        encoded = json.dumps(rows[request_id], ensure_ascii=False)
        ev.check('raw record respects actual-model permission',
                 rows[request_id]['model_name'] == REQUESTED and (UPSTREAM in encoded) == allowed,
                 actor=role, record=label, expected_actual=allowed, saw_actual=UPSTREAM in encoded, stop=False)
    # Open each displayed detail from its own result row. Common log details
    # use the list response directly, so capture that very response above.
    detail_buttons = page.locator('tr').filter(has_text=REQUESTED).locator(
        'button[title="Click to view full details"], button[title="点击查看详细信息"]')
    detail_buttons.first.wait_for(state='visible')
    ev.check('three rendered rows expose their detail actions', detail_buttons.count() == 3, actor=role)
    for index in range(3):
        detail_buttons.nth(index).click()
        dialog = page.get_by_role('dialog')
        dialog.wait_for(state='visible')
        text = dialog.inner_text()
        # The table shows the requested alias. A detail without a model mapping
        # may omit the mapping panel altogether. Authorized details show both names.
        ev.check('rendered log detail respects actual-model permission',
                 (UPSTREAM in text) == allowed and (not allowed or REQUESTED in text), actor=role,
                 displayed_row=index, expected_actual=allowed, detail_has_request=REQUESTED in text,
                 detail_has_upstream=UPSTREAM in text, stop=False)
        page.keyboard.press('Escape')
        dialog.wait_for(state='hidden')


def observe(browser, make_context, origin, credentials, samples, ev, require_proof):
    from browser_scenario import signin

    root = s.Session(origin, ev, 'r1').login(credentials['passwords']['r1'], 100)
    viewer = s.Session(origin, ev, 'd2').login(credentials['passwords']['d2'], 5)
    for role, allowed in [('a', False), ('d1', False), ('r1', True), ('d2', True)]:
        context = make_context(browser)
        try:
            page = context.new_page()
            page.set_default_timeout(30000)
            signin(page, origin, role, credentials, ev)
            inspect_page(page, origin, role, allowed, samples, ev)
            if role == 'd2':
                apply_permissions(root, viewer, {'usage_log': {'read': True, 'actual_model_view': False}},
                                  'revoke actual-model-only grant', password=credentials['passwords']['r1'],
                                  require_proof=require_proof)
                inspect_page(page, origin, role, False, samples, ev)
        finally:
            context.close()
    if require_proof:
        admin = s.Session(origin, ev, 'admin').login(credentials['passwords']['admin'], 10)
        context = make_context(browser)
        try:
            page = context.new_page()
            page.set_default_timeout(30000)
            signin(page, origin, 'admin', credentials, ev)
            for read in (True, False):
                apply_permissions(root, admin, {'usage_log': {'read': read, 'actual_model_view': False,
                                    'export': False}}, 'regular administrator explicit log policy ' + str(read),
                                  password=credentials['passwords']['r1'], require_proof=True)
                inspect_page(page, origin, 'admin', False, samples, ev, self_scope=not read)
                if read:
                    button = page.get_by_role('button', name='Export', exact=True)
                    ev.check('global log read alone does not show the export action', not button.is_visible(),
                             actor='admin', read=True, export=False)
        finally:
            context.close()
            admin.logout()
    viewer.logout()
    root.logout()


if __name__ == '__main__':
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--baseline-exe', type=Path, required=True)
    parser.add_argument('--fixture', type=Path, required=True)
    parser.add_argument('--name', required=True)
    args = parser.parse_args()
    seed(s.inside_home(args.fixture), s.inside_home(s.HOME / args.name), args.baseline_exe.resolve(strict=True))
