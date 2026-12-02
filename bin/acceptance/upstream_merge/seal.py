import json
from datetime import datetime
from pathlib import Path
import stat
import scenario as s


def seal(directory, binary=s.BASELINE, evidence=None, observation=None):
    source = directory / 'private' / 'seed-runtime' / 'gateway.db'
    ev = evidence or s.Evidence(directory)
    data = s.collect_state(source)
    checks = [
            sorted(row['role'] for row in data['users']) == [1, 1, 5, 5, 10, 100, 100],
            sum(r['invite_blank'] for r in data['users'] if r['username'] == s.ACCOUNTS['a']) == 1,
            sum(r['snapshot_amount'] == 4321 and r['snapshot_duration'] == 3 and r['status'] == 1 for r in data['redemptions']) == 2,
            any(r['quota'] == 2345 and r['status'] == 1 for r in data['redemptions']),
            data['plan'][0]['total_amount'] == 9999 and data['plan'][0]['max_purchase_per_user'] == 1,
            any(r['source'] == 'balance' and r['amount_total'] == 4321 for r in data['subscriptions']),
            sorted(r['fulfillment_status'] for r in data['results']) == ['issued', 'pending'],
            any(r['payment_method'] == 'manual_wechat' and r['status'] == 'pending' for r in data['topups']),
            any(r['payment_method'] == 'manual_wechat' and r['status'] == 'pending' for r in data['subscription_orders']),
            len(data['policy']) >= 5, any(r['status'] == 'open' for r in data['lottery']),
        ]
    ev.check('pending business records verified after process exit', all(checks), predicates=checks)
    s.prepare_closed_db(source, ev)
    names = ['closed-source.sqlite', 'baseline-input.sqlite', 'upgrade-input.sqlite']
    hashes = {name: s.copy_closed_database(source, directory / name) for name in names}
    ev.check('all immutable input copies match closed source', len(set(hashes.values())) == 1 and
             next(iter(hashes.values())) == s.file_sha(source), hashes=hashes)
    for name in names:
        (directory / name).chmod(stat.S_IREAD)
    s.json_file(directory / 'before.json', data)
    stamp = datetime.now().astimezone().isoformat(timespec='seconds')
    manifest = {'ready': True, 'first_sealed_at': stamp, 'source_commit': '68344f62af966660fbb938f852e6353f0de09b22',
                'binary': str(binary), 'binary_sha256': s.file_sha(binary), 'closed_databases': hashes,
                'raw_length': source.stat().st_size, 'start_from_working_copy': True,
                'seed_http_observation': observation or 'Completed normal setup, login, management and user operations. Gateway exited before checkpoint and copy.'}
    s.json_file(directory / 'snapshot-ready.json', manifest)
    print(stamp, source.stat().st_size, hashes[names[2]], directory / names[2])
    return hashes

if __name__ == '__main__':
    import sys
    seal(s.inside_home(s.HOME / sys.argv[1]))
