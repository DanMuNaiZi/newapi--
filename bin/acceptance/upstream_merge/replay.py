"""Replay normal dashboard HTTP operations on a disposable working copy of a sealed fixture."""
import argparse
from datetime import datetime
import json
import os
from pathlib import Path
import secrets
import shutil
import sqlite3
import sys
from urllib.parse import quote

import scenario as s


def verify_capabilities(acc, expected, ev, label):
    data = s.get_data(acc, label + ' capability document', s.SELF)
    matrix = data['permissions']['admin_permissions']
    observed = {f'{r}.{a}': bool(matrix.get(r, {}).get(a)) for r, a in expected}
    ev.check(label + ' effective capabilities', all(observed[f'{r}.{a}'] == value for (r,a), value in expected.items()),
             actor=acc.actor, observed=observed)


def apply_permissions(root, actor, rules, label, *, password, require_proof):
    data = s.get_data(root, 'read management form ' + label, '/api/user/' + str(actor.uid))
    payload = {'id': actor.uid, 'username': data['username'], 'display_name': data['display_name'],
               'group': data['group'], 'role': data['role'], 'quota': data['quota'], 'admin_permissions': rules}
    scope = 'admin.user.update'
    # Existing releases save the authenticated management form directly. Upgraded releases return
    # a dedicated, machine-readable step-up challenge. Only that challenge initiates verification.
    http, reply = root.send('PUT', '/api/user/', payload)
    direct = http == 200 and isinstance(reply, dict) and reply.get('success') is True
    challenge = http == 403 and isinstance(reply, dict) and reply.get('code') == 'SECURITY_PROOF_REQUIRED'
    root.ev.check('management proof contract ' + label, challenge if require_proof else direct,
                  actor=root.actor, target_id=actor.uid, method='PUT', route='/api/user/',
                  expected_step_up=require_proof, proof_required=challenge, **s.response_facts(http, reply))
    if direct:
        return
    # Confirm the rejected save left the old permissions in place.
    observed = s.get_data(root, 'check unchanged form before step-up ' + label, '/api/user/' + str(actor.uid))
    root.ev.check('proof gate leaves permissions unchanged ' + label,
                  observed.get('admin_permissions') == data.get('admin_permissions'), target_id=actor.uid)
    methods = s.get_data(root, 'read supported verification methods ' + label, '/api/verify/methods?scope=' + scope)
    password_available = any(opt.get('method') == 'password' and opt.get('available') is True for opt in methods['methods'])
    root.ev.check('authenticated operator can confirm with password ' + label,
                  password_available and methods.get('scope') == scope and not methods.get('password_encryption_enabled'),
                  actor=root.actor, scope=scope, password_available=password_available)
    receipt = root.call('confirm admin user update ' + label, 'POST', '/api/verify',
                        {'method':'password', 'scope':scope, 'context':{'user_id':actor.uid}, 'password':password})['data']
    proof = receipt.get('proof_token')
    root.ev.check('scoped management verification issued ' + label,
                  isinstance(proof, str) and bool(proof) and receipt.get('scope') == scope and receipt.get('method') == 'password',
                  actor=root.actor, target_id=actor.uid, scope=scope, verification_method=receipt.get('method'))
    root.call(label, 'PUT', '/api/user/', payload, headers={'X-Security-Proof':proof})


def grant_scenario(acc, ev, passwords, require_proof):
    root, root2, adm, d1, d2, a = [acc[key] for key in ('r1', 'r2', 'admin', 'd1', 'd2', 'a')]
    for actor in (root, root2):
        catalog = s.get_data(actor, 'open Root permission catalog', '/api/authz/catalog')
        ev.check('permission resource catalog returned', bool(catalog.get('resources')), actor=actor.actor)
    for actor in (adm, d1, d2, a):
        actor.call('Root-only editor denied', 'GET', '/api/authz/catalog', expect=403)
    adm.call('legacy administrator reads users', 'GET', '/api/user/')
    adm.call('legacy administrator explicit deny lottery', 'GET', s.DRAW, expect=403)
    verify_capabilities(adm, {('lottery','read'): False, ('user','read'): True}, ev, 'legacy admin')
    verify_capabilities(d1, {('lottery','read'): True, ('user','read'): True, ('redemption','write'): False}, ev, 'first delegate initial')
    verify_capabilities(d2, {('redemption','read'): True, ('subscription','read'): True, ('lottery','read'): False}, ev, 'second delegate initial')
    d1.call('initial d1 user list allowed', 'GET', '/api/user/')
    d1.call('initial d1 draw list allowed', 'GET', s.DRAW)
    d2.call('initial d2 redemption list allowed', 'GET', s.R250)
    d2.call('initial d2 draw list denied', 'GET', s.DRAW, expect=403)
    a.call('ordinary user denied management', 'GET', '/api/user/', expect=403)
    d1.call('d1 without redemption permission', 'GET', s.R250, expect=403)
    payload = {'name':'scenario-delegate','count':1,'quota':50,'reward_type':'quota'}
    apply_permissions(root2, d1, {'redemption': {'read':True,'write':False}}, 'root grants read only', password=passwords[root2.actor], require_proof=require_proof)
    d1.call('d1 now reads redemption records', 'GET', s.R250)
    d1.call('read-only d1 cannot issue code', 'POST', s.R250, payload, expect=403)
    apply_permissions(root, d1, {'redemption':{'read': True, 'write': True}}, 'root grants one write operation', password=passwords[root.actor], require_proof=require_proof)
    issued = d1.call('temporarily authorized d1 issues real code', 'POST', s.R250, payload)['data']
    ev.check('exactly one code was issued by delegate', len(issued) == 1 and bool(issued[0]), issued_count=len(issued))
    apply_permissions(root, d1, {'redemption':{'read':False,'write':False}}, 'root revokes temporary read and write', password=passwords[root.actor], require_proof=require_proof)
    d1.call('same d1 session loses read immediately', 'GET', s.R250, expect=403)
    d1.call('same d1 session loses write immediately', 'POST', s.R250, payload, expect=403)
    d1.call('d1 original separate resource still available', 'GET', s.DRAW)
    d2.call('d2 permissions survive d1 revocation', 'GET', s.R250)
    d2.call('d2 still lacks lottery read', 'GET', s.DRAW, expect=403)


def preview_scenario(acc, ev, before):
    root, root2, a, b = [acc[key] for key in ('r1', 'r2', 'a', 'b')]
    balances = {r['id']:r['quota'] for r in before['users']}
    result_ids = {r['user_id']:r['id'] for r in before['results']}
    for actor, member in ((root,a), (root,b), (root2,a)):
        preview = actor.call('start account preview ' + member.actor, 'POST', f'/api/user/{member.uid}/preview', {})['data']
        ev.check('preview returned intended target and expiry', preview.get('target', {}).get('id') == member.uid and
                 preview.get('expires_at', 0) > 0 and bool(preview.get('token')), target_id=member.uid, actor=actor.actor)
        hdr = {s.PREVIEW_HEADER:preview['token']}
        viewed = actor.call('read preview identity', 'GET', s.SELF, headers=hdr)['data']
        ev.check('preview identity and balance match fixture', viewed.get('id') == member.uid and viewed.get('quota') == balances[member.uid],
                 actor=actor.actor, target=member.actor, user_id=viewed.get('id'), quota=viewed.get('quota'))
        hist = actor.call('read target lottery history through preview', 'GET', '/api/lottery/results/self', headers=hdr)['data']
        ev.check('preview sees only target history', [entry['id'] for entry in hist] == [result_ids[member.uid]], target=member.actor)
        affiliate = actor.call('read affiliate page through preview', 'GET', '/api/user/aff', headers=hdr)['data']
        ev.check('preview invitation matches current target', bool(affiliate) == (member.actor == 'b'), target=member.actor, blank=not bool(affiliate))
        if member is a:
            actor.call('preview blocks claim', 'POST', f'/api/lottery/results/{result_ids[a.uid]}/claim', {}, headers=hdr, expect=403)
            actor.call('preview blocks profile save', 'PUT', s.SELF, {'display_name':'Scenario A'}, headers=hdr, expect=403)
            actor.call('preview blocks wallet redemption', 'POST', s.REDEEM, {}, headers=hdr, expect=403)
            actor.call('preview blocks session management read', 'GET', '/api/user/sessions', headers=hdr, expect=403)
        own = s.get_data(actor, 'exit preview and read current Root', s.SELF)
        ev.check('Root identity restored after preview', own['id'] == actor.uid and own['role'] == 100, user_id=own['id'], role=own['role'])
    for actor in (acc['admin'], acc['d1'], a):
        actor.call('non-Root cannot initiate preview', 'POST', f'/api/user/{b.uid}/preview', {}, expect=403)
    own_a = s.get_data(a, 'check untouched A after preview', s.SELF)
    ev.check('empty invitation and A wallet unchanged after preview', not own_a['aff_code'] and own_a['quota'] == balances[a.uid],
             invitation_blank=not own_a['aff_code'], wallet=own_a['quota'])


def balances(actor, label):
    return s.get_data(actor, label, s.SELF)['quota']


def subscriptions(actor, label):
    data = s.get_data(actor, label, '/api/subscription/self')
    return [row['subscription'] for row in data['all_subscriptions']]


def subscription_redemption(acc, keys, ev):
    a = acc['a']
    plan = s.get_data(a, 'current purchase catalog', '/api/subscription/plans')[0]['plan']
    ev.check('live plan is updated and purchase cap one', (plan['duration_value'], plan['total_amount'], plan['max_purchase_per_user']) == (7,9999,1),
             duration_days=plan['duration_value'], quota=plan['total_amount'], cap=plan['max_purchase_per_user'])
    before = subscriptions(a, 'A active original paid subscription')
    wallet1 = balances(a, 'A wallet before code')
    response = a.call('ordinary purchase still blocked by plan cap', 'POST', '/api/subscription/balance/pay', {'plan_id':plan['id']},expect='denied')
    reason = response.get('message','')
    ev.check('ordinary purchase explicitly reports cap', '购买上限' in reason or 'purchase limit' in reason.lower(), cap_recognized='上限' in reason or 'limit' in reason.lower())
    key = keys['old_subscription'][0]
    reply = a.call('redeem historical subscription after purchase limit', 'POST', s.REDEEM, {'key':key})
    after = subscriptions(a, 'A subscription after reward')
    gained = [r for r in after if r['id'] not in {item['id'] for item in before}]
    wallet2 = balances(a, 'A wallet after historical subscription code')
    ev.check('old code grants exactly one original subscription with zero wallet change', reply.get('reward_type') == 'subscription' and
             len(gained) == 1 and gained[0]['source'] == 'redemption' and gained[0]['amount_total'] == 4321 and
             gained[0]['end_time']-gained[0]['start_time'] == 259200 and wallet2 == wallet1,
             instance_delta=len(gained), wallet_delta=wallet2-wallet1,
             awarded_quota=gained[0]['amount_total'] if gained else None,
             duration_seconds=gained[0]['end_time']-gained[0]['start_time'] if gained else None,
             source=gained[0]['source'] if gained else None)
    a.call('second redemption of consumed subscription code rejected', 'POST', s.REDEEM, {'key':key}, expect='denied')
    a.call('redeem historical quota code', 'POST', s.REDEEM, {'key':keys['old_quota'][0]})
    a.call('repeat historical quota code rejected', 'POST', s.REDEEM, {'key':keys['old_quota'][0]}, expect='denied')
    after_quota = balances(a, 'A wallet after legacy quota code')
    end = subscriptions(a, 'A subscriptions after repeated operations')
    ev.check('legacy quota code adds 2345 exactly once', after_quota-wallet2 == 2345 and len(end) == len(after),
             wallet_delta=after_quota-wallet2, subscription_delta=len(end)-len(after))


def lottery_replay(acc, ev, before):
    a, b, root = acc['a'], acc['b'], acc['r1']
    closed, open_plan = [next(p['id'] for p in before['lottery'] if p['title'] == label) for label in (s.LOTTERY_TITLE, s.OPEN_LOTTERY_TITLE)]
    pending = s.get_data(a, 'A opens pending historical prize', '/api/lottery/results/self/pending')
    own = s.get_data(b, 'B retrieves own historical code award', '/api/lottery/results/self')
    ev.check('pending and issued records belong to separate winners', len(pending) == 1 and len(own) == 1 and
             pending[0]['user_id'] == a.uid and own[0]['user_id'] == b.uid and
             pending[0]['fulfillment_status']=='pending' and own[0]['fulfillment_status']=='issued' and bool(own[0]['redemption_code']),
             pending_count=len(pending),issued_count=len(own))
    public = s.get_data(a, 'A opens redacted public results page', f'/api/lottery/plans/{closed}/results/page')
    rows = s.list_items(public)
    ev.check('public winners page omits redemption code', len(rows)==2 and own[0]['redemption_code'] not in json.dumps(public), rows=len(rows))
    a0,b0 = balances(a,'A wallet before claiming'), balances(b,'B wallet before prize code')
    a.call('A claims pre-upgrade pending reward', 'POST', f"/api/lottery/results/{pending[0]['id']}/claim", {})
    # Older versions may report an idempotent success. The observable balance must only change once.
    status, duplicate = a.send('POST',f"/api/lottery/results/{pending[0]['id']}/claim",{})
    ev.check('repeat claim responded', isinstance(duplicate,dict) and status in {200,400,409}, **s.response_facts(status,duplicate))
    b.call('issued-code prize cannot be directly claimed', 'POST', f"/api/lottery/results/{own[0]['id']}/claim", {}, expect='denied')
    b.call('B redeems issued lottery code', 'POST', s.REDEEM, {'key':own[0]['redemption_code']})
    b.call('issued lottery code cannot grant twice', 'POST', s.REDEEM, {'key':own[0]['redemption_code']}, expect='denied')
    a1,b1 = balances(a,'A wallet after claim'), balances(b,'B wallet after prize code')
    ev.check('lottery awards post exactly once', a1-a0 == 3456 and b1-b0 == 4567, A_delta=a1-a0, B_delta=b1-b0)
    pending2 = s.get_data(a, 'claimed historical prize leaves pending list', '/api/lottery/results/self/pending') or []
    ev.check('historical pending queue empty after claim', not pending2, pending=len(pending2))
    for actor in (a,b):
        notices = s.get_data(actor,'winner opens own notifications', '/api/lottery/notifications/self')
        ids = [n['id'] for n in notices if n['plan_id']==closed]
        actor.call('winner marks notification as read', 'POST','/api/lottery/notifications/self/read', {'ids':ids})
        refreshed = s.get_data(actor,'refresh winner notifications','/api/lottery/notifications/self')
        ev.check('existing notification persisted as read', len(ids)>0 and all(n['read_at']>0 for n in refreshed if n['id'] in ids), actor=actor.actor, notices=len(ids))
    a.call('A opens eligible ongoing activity', 'GET', f'/api/lottery/plans/{open_plan}')
    b.call('B cannot view ineligible ongoing activity', 'GET', f'/api/lottery/plans/{open_plan}', expect='denied')
    b.call('B cannot join ineligible ongoing activity', 'POST', f'/api/lottery/{open_plan}/join',{}, expect='denied')
    def members():
        return s.get_data(root, 'inspect participants of old ongoing activity', f'{s.DRAW}/{open_plan}/participants') or []
    a.call('A leaves old ongoing activity', 'POST', f'/api/lottery/{open_plan}/leave', {})
    ev.check('no joined participants after A leaves', not [p for p in members() if p['status']=='joined'])
    a.call('A rejoins old ongoing activity', 'POST', f'/api/lottery/{open_plan}/join', {})
    rows = members()
    ev.check('exactly one active participant after rejoining', [p['user_id'] for p in rows if p['status']=='joined']==[a.uid])
    root.call('draw previously open activity exactly once', 'POST', f'{s.DRAW}/{open_plan}/draw',{'reason':'Replay of an existing open activity'})
    root.call('duplicate draw rejected', 'POST', f'{s.DRAW}/{open_plan}/draw',{'reason':'Duplicate click'},expect='denied')


def wechat_replay(acc, keys, ev, before):
    b,root = acc['b'],acc['r2']
    trade = keys['wallet_order']
    existing = s.list_items(s.get_data(b, 'B lists pending own wallet order', '/api/user/topup/self'))
    ev.check('pending wallet order visible to B', any(r['trade_no']==trade and r['status']=='pending' for r in existing))
    start = balances(b,'B wallet before manual confirmation')
    for count in range(2):
        root.call(f'confirm existing wallet order {count+1}', 'POST', '/api/user/topup/manual-wechat/complete', {'trade_no':trade})
    end = balances(b,'B wallet after two confirmations')
    expected = next(r['amount'] for r in before['topups'] if r['payment_method']=='manual_wechat') * 500000
    ev.check('wallet confirmation posts once', end-start == expected, wallet_before=start, wallet_after=end, wallet_delta=end-start, expected=expected)
    history = s.list_items(s.get_data(b,'B refreshes wallet order history', '/api/user/topup/self'))
    ev.check('manual wallet order closed', any(r['trade_no']==trade and r['status']=='success' for r in history))
    repeat = b.call('B requests a second wallet order for expiry', 'POST','/api/user/manual-wechat/pay', {'amount': 10})['data']
    root.call('expire second manual wallet order', 'POST','/api/user/topup/manual-wechat/expire', {'trade_no':repeat['trade_no']})
    ev.check('expiration leaves B balance unchanged', balances(b,'B balance after order expiry') == end)
    trade2 = quote(keys['subscription_order'], safe='')
    orig = subscriptions(b,'B subscriptions before manual subscription confirmation')
    for count in range(2):
        root.call(f'confirm existing manual subscription order {count+1}', 'POST', f'/api/subscription/admin/orders/{trade2}/complete', {})
    new = subscriptions(b,'B subscriptions after duplicate confirmation')
    gained = [row for row in new if row['id'] not in {r['id'] for r in orig}]
    ev.check('manual subscription opens once', len(gained)==1 and gained[0]['amount_total']==9999, instance_delta=len(gained),
             quota=gained[0]['amount_total'] if gained else None)
    # The original owner is now at the project's purchase cap. Another registered fixture account requests an independent order.
    admin = acc['admin']
    expiry = admin.call('separate manual subscription for expiry', 'POST','/api/subscription/manual-wechat/pay', {'plan_id':before['plan'][0]['id']})['data']
    target = quote(expiry['trade_no'], safe='')
    root.call('expire separate manual subscription order', 'POST',f'/api/subscription/admin/orders/{target}/expire', {})
    final_orders = s.list_items(s.get_data(root,'admin inspects subscription order outcomes','/api/subscription/admin/orders'))
    ev.check('confirmed and expired manual subscriptions have distinct states', any(r['trade_no']==keys['subscription_order'] and r['status']=='success' for r in final_orders)
             and any(r['trade_no']==expiry['trade_no'] and r['status']=='expired' for r in final_orders))


def subscription_award_paths(acc, ev, before):
    root, winner = acc['r1'], acc['a']
    plan_id = before['plan'][0]['id']
    wallet = balances(winner, 'wallet before subscription awards')
    for mode in ('auto', 'self_claim', 'redemption_code'):
        prize = {'name': 'Subscription ' + mode, 'quantity': 1, 'reward_type': 'subscription',
                 'subscription_plan_id': plan_id, 'fulfillment_mode': mode, 'claim_expire_seconds': 86400}
        prior = subscriptions(winner, 'instances before ' + mode)
        plan = root.call('create subscription lottery ' + mode, 'POST', s.DRAW,
                         s.lottery_base('Award ' + mode, [winner.uid], [prize]))['data']['id']
        winner.call('eligible user joins subscription lottery', 'POST', f'/api/lottery/{plan}/join')
        root.call('draw subscription lottery', 'POST', f'{s.DRAW}/{plan}/draw', {'reason': 'Subscription award audit'})
        root.call('second draw rejected', 'POST', f'{s.DRAW}/{plan}/draw',
                  {'reason': 'Check repeat'}, expect='denied')
        own = s.get_data(winner, 'winner opens subscription prize record', '/api/lottery/results/self')
        award = next(row for row in own if row['plan_id'] == plan)
        expected = {'auto': 'fulfilled', 'self_claim': 'pending', 'redemption_code': 'issued'}[mode]
        ev.check('subscription prize state after draw', award['fulfillment_status'] == expected, mode=mode,
                 status=award['fulfillment_status'], result_id=award['id'])
        claim = f"/api/lottery/results/{award['id']}/claim"
        if mode == 'self_claim':
            winner.call('winner claims own subscription', 'POST', claim)
            winner.call('second subscription claim rejected', 'POST', claim, expect='denied')
        elif mode == 'redemption_code':
            winner.call('issued subscription cannot also be claimed', 'POST', claim, expect='denied')
            winner.call('winner redeems subscription award', 'POST', s.REDEEM, {'key': award['redemption_code']})
            winner.call('second subscription code redemption rejected', 'POST', s.REDEEM,
                        {'key': award['redemption_code']}, expect='denied')
        current = subscriptions(winner, 'instances after ' + mode)
        added = [row for row in current if row['id'] not in {item['id'] for item in prior}]
        expected_source = 'redemption' if mode == 'redemption_code' else 'lottery'
        wallet_delta = balances(winner, 'wallet after ' + mode) - wallet
        ev.check('winning subscription posts exactly once with no wallet credit', len(added) == 1 and
                 added[0]['amount_total'] == 9999 and added[0]['source'] == expected_source and
                 wallet_delta == 0, mode=mode, instance_delta=len(added),
                 source=added[0]['source'] if added else None, wallet_delta=wallet_delta)
    code = root.call('create a quota code to edit', 'POST', s.R250,
                     {'name': 'change reward type', 'count': 1, 'quota': 811, 'reward_type': 'quota'})['data'][0]
    codes = s.list_items(s.get_data(root, 'read issued code metadata', s.R250 + '?page_size=100'))
    row = next(item for item in codes if item['name'] == 'change reward type')
    root.call('convert quota code to subscription in management', 'PUT', s.R250,
              {'id': row['id'], 'name': 'changed subscription', 'reward_type': 'subscription',
               'quota': 0, 'subscription_plan_id': plan_id})
    prior = subscriptions(winner, 'instances before converted code')
    winner.call('record entitlement from converted code', 'POST', s.REDEEM, {'key': code})
    current = subscriptions(winner, 'instances after converted code')
    added = [row for row in current if row['id'] not in {item['id'] for item in prior}]
    ev.check('converted code issues the saved subscription only', len(added) == 1 and
             added[0]['source'] == 'redemption' and added[0]['amount_total'] == 9999 and
             balances(winner, 'balance after converted code') == wallet, instance_delta=len(added))


def role_reports_and_invites(acc, ev, private, require_proof, database):
    root, a, b, channels, reports = [acc[key] for key in ('r1', 'a', 'b', 'd1', 'd2')]
    for actor, rules in [(channels, {'channel': {'read': True, 'write': False}, 'report': {'read': False}}),
                         (reports, {'report': {'read': True}, 'channel': {'read': False}})]:
        apply_permissions(root, actor, rules, 'independent channel and report grants ' + actor.actor,
                          password=private['passwords']['r1'], require_proof=require_proof)
    with s.db_connection(database) as conn:
        channel = conn.execute('SELECT id FROM channels WHERE name=?', ('Acceptance upstream',)).fetchone()[0]
        rows = conn.execute('SELECT type,quota,resource_quota FROM logs WHERE channel_id=? AND type IN (2,5,6)',
                            (channel,)).fetchall()
    path = f'/api/channel/{channel}/usage-summary?period=week'
    summary = s.get_data(channels, 'channel reader opens channel usage', path)
    charges = sum((row['quota'] or 0) * (1 if row['type'] == 2 else -1) for row in rows if row['type'] != 5)
    resources = sum((row['resource_quota'] or 0) * (1 if row['type'] == 2 else -1) for row in rows if row['type'] != 5)
    ev.check('same sealed usage rows reconcile resources and charges', len(rows) == 3 and
             (summary['charged_quota'], summary['resource_quota'], summary['resource_coverage_complete']) ==
             (charges, resources, False), resources=resources, charged=charges, records=len(rows))
    channels.call('channel reader cannot open reports', 'GET', '/api/data/users', expect=403)
    reports.call('report reader opens dashboard report', 'GET', '/api/data/users')
    reports.call('report reader cannot see channels', 'GET', path, expect=403)
    apply_permissions(root, channels, {'channel': {'read': False}}, 'revoke channel read only',
                      password=private['passwords']['r1'], require_proof=require_proof)
    channels.call('former channel reader now denied', 'GET', path, expect=403)
    reports.call('other report reader remains authorized', 'GET', '/api/data/users')
    for actor in (a, b, root):
        rankings = s.get_data(actor, 'open weekly usage rankings', '/api/usage-rankings?period=week')
        visible = actor == root
        known = any(item['username'] == s.ACCOUNTS['a'] for item in rankings['users'])
        ev.check('ranking subject and identity permission', bool(rankings.get('my_rank')) == (actor == a)
                 and known == visible and rankings['identity_visible'] == visible,
                 actor=actor.actor, my_rank=(rankings.get('my_rank') or {}).get('rank'), identity_visible=known)
    now = int(datetime.now().timestamp())
    root.call('create active invitation campaign', 'POST', '/api/referral-campaign/admin/campaigns',
              {'title': 'Preview invitation history', 'enabled': True, 'start_time': now - 60,
               'end_time': now + 86400, 'inviter_reward_usd': '0.01', 'invitee_reward_usd': '0.01'})
    invitation = s.get_data(b, 'B reads their invitation', '/api/user/aff')
    guest = s.Session(root.url, ev, 'guest')
    guest.call('register using B invitation', 'POST', '/api/user/register',
               {'username': 'review_invitee', 'password': secrets.token_urlsafe(24), 'aff_code': invitation})
    for target in (a, b):
        own = s.get_data(target, 'read invitation history directly', '/api/referral-campaign/self')
        credential = root.call('open target preview for invitation history', 'POST',
                               f'/api/user/{target.uid}/preview')['data']['token']
        projected = root.call('read invitation history in preview', 'GET', '/api/referral-campaign/self',
                              headers={s.PREVIEW_HEADER: credential})['data']
        ev.check('Root sees exactly the target invitation events', projected['events'] == own['events']
                 and len(own['events']) == (1 if target == b else 0),
                 target=target.actor, event_count=len(own['events']))


def run():
    parser = argparse.ArgumentParser()
    parser.add_argument('--exe',required=True,type=Path)
    parser.add_argument('--fixture',type=Path,default=s.HOME/'fixture')
    parser.add_argument('--kind',choices=('baseline','upgrade'),default='baseline')
    parser.add_argument('--name',required=True)
    parser.add_argument('--port',type=int)
    parser.add_argument('--extended',action='store_true',
                        help='check subscription payouts, changed code types, reports and invitations on a model_logs fixture')
    args = parser.parse_args()
    folder=s.inside_home(s.HOME/args.name)
    folder.mkdir()
    private_dir=folder/'private'
    private_dir.mkdir()
    runtime=private_dir/'runtime'
    runtime.mkdir()
    exe=args.exe.resolve(strict=True)
    fixture=s.inside_home(args.fixture)
    manifest=json.loads((fixture/'snapshot-ready.json').read_text(encoding='utf-8-sig'))
    src=fixture/(args.kind+'-input.sqlite')
    work=runtime/'gateway.db'
    ev=s.Evidence(folder)
    private=json.loads((fixture/'private/credentials.json').read_text(encoding='utf-8-sig'))
    # Read SQLite only from writable copies. SQLite can create read-side WAL index files when the original is opened.
    seed_hash=s.copy_closed_database(src,work)
    ev.check('sealed input digest matches the manifest',seed_hash==manifest['closed_databases'][src.name],sha256=seed_hash)
    before=s.collect_state(work)
    s.json_file(folder/'before.json',before)
    original=s.private_business_keys(work,before)
    summary={'binary':str(exe),'binary_sha256':s.file_sha(exe),'kind':args.kind,'started_utc':s.now_utc(),
             'input_sha256':seed_hash,'data_inputs_from':'sealed application-generated fixture','groups':{}}
    try:
        with s.gateway(exe,runtime,private,ev,args.port) as url:
            acc=s.account_sessions(url,ev,private)
            actions = [('permissions', lambda: grant_scenario(acc,ev,private['passwords'],args.kind=='upgrade')),
                                  ('preview',lambda:preview_scenario(acc,ev,before)),
                                  ('subscription_code',lambda:subscription_redemption(acc,original,ev)),
                                  ('lottery',lambda:lottery_replay(acc,ev,before)),
                       ('manual_wechat',lambda:wechat_replay(acc,original,ev,before))]
            if args.extended:
                actions.extend([('subscription_awards', lambda: subscription_award_paths(acc, ev, before)),
                                ('reports_invites', lambda: role_reports_and_invites(acc, ev, private, args.kind == 'upgrade', work))])
            for title, action in actions:
                try:
                    action()
                    summary['groups'][title]='pass'
                except Exception as exc:
                    summary['groups'][title]='fail'
                    ev.check('group incomplete ' + title,False,stop=False,error_class=type(exc).__name__)
            for actor in acc.values():
                try:
                    actor.logout()
                except Exception as exc:
                    ev.check('logout incomplete',False,stop=False,actor=actor.actor,error_class=type(exc).__name__)
        s.prepare_closed_db(work,ev)
        after=s.collect_state(work)
        s.json_file(folder/'after.json',after)
        ev.check('legacy invitation stayed blank in SQLite after preview',
                 next(r['invite_blank'] for r in after['users'] if r['username']==s.ACCOUNTS['a'])==1)
        with s.gateway(exe,runtime,private,ev,args.port) as url:
            d1=s.Session(url,ev,'d1').login(private['passwords']['d1'],5)
            d1.call('revoked authorization still denied after restart','GET',s.R250,expect=403)
            d1.call('historical lottery allow survives restart','GET',s.DRAW)
            d1.logout()
        s.prepare_closed_db(work,ev)
        persisted=s.collect_state(work)
        ev.check('same business projection after second startup and shutdown',after==persisted)
        ev.check('input checksum still matches across replay',s.file_sha(src)==seed_hash)
    finally:
        summary.update({'ended_utc':s.now_utc(),'checks':ev.count,'failures':ev.failures})
        s.json_file(folder/'summary.json',summary)
        print(json.dumps({'groups':summary['groups'],'checks':ev.count,'failures':ev.failures}))
    return 0 if ev.failures==0 else 1

if __name__=='__main__':
    try:
        sys.exit(run())
    except (s.ScenarioError, OSError, KeyError, sqlite3.Error, ValueError) as exc:
        print(str(exc) if isinstance(exc,s.ScenarioError) else type(exc).__name__,file=sys.stderr)
        sys.exit(1)
