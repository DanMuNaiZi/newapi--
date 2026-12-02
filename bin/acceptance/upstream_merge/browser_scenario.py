from __future__ import annotations

import argparse
import json
import os
from pathlib import Path
import re
import sys
import time
from urllib.parse import urlsplit

import scenario as s
from replay import apply_permissions, balances, subscriptions

LANG_VIEW = re.compile('View as user|以用户身份查看', re.I)
LANG_EXIT = re.compile('Exit preview|退出预览', re.I)
LANG_RO = re.compile('User preview is read-only|用户预览为只读模式', re.I)
LANG_CREATE = re.compile('^Create Code$|^创建兑换码$|^创建码$', re.I)
LANG_CATALOG = re.compile('^Redemption Codes$|^兑换码$', re.I)


def local_path(url):
    return urlsplit(url).path.rstrip('/') or '/'


def signin(page, url, role, private, ev):
    page.goto(url + '/sign-in', wait_until='domcontentloaded')
    name = page.locator('input[name="username"]')
    password = page.locator('input[name="password"]')
    name.wait_for(state='visible')
    snapshot = page.locator('form').aria_snapshot()
    ev.check('browser production sign-in rendered', 'textbox' in snapshot and page.locator('form button[type="submit"]').count()==1, actor=role)
    name.fill(s.ACCOUNTS[role]); password.fill(private['passwords'][role])
    with page.expect_response(lambda r: local_path(r.url)=='/api/user/login' and r.request.method=='POST') as submitted:
        page.locator('form button[type="submit"]').click(no_wait_after=True)
    answer=submitted.value.json()
    user=answer.get('data',{}).get('user',{})
    ev.check('browser credentials accepted',answer.get('success') is True and user.get('role')==s.ROLES[role],
             actor=role, http=submitted.value.status, user_id=user.get('id'), role=user.get('role'))
    page.wait_for_url(lambda address: local_path(address)!='/sign-in',wait_until='domcontentloaded')
    return user['id']


def go_menu(page,path):
    link=page.locator(f'a[href="{path}"]:visible,a[href="{path}/"]:visible').first
    link.wait_for(state='visible')
    link.click()
    page.wait_for_url(lambda address:local_path(address)==path)


def only_local(route, origin, counter):
    if route.request.url.startswith((origin + '/', 'data:', 'blob:', 'about:')):
        route.continue_()
    else:
        counter['external_requests_intercepted']+=1
        route.abort()


def browser_preview(context, origin, private, before, ev, shots):
    page=context.new_page()
    page.set_default_timeout(45000)
    root_id=signin(page,origin,'r1',private,ev)
    by_role={role:next(row for row in before['users'] if row['username']==s.ACCOUNTS[role]) for role in ('a','b')}
    for role, target in by_role.items():
        go_menu(page,'/users')
        row=page.get_by_role('row').filter(has=page.get_by_text(s.ACCOUNTS[role], exact=True))
        row.wait_for(state='visible')
        ev.check('user list exposes preview action', row.get_by_role('button',name=LANG_VIEW).is_visible(),target=role)
        with page.expect_response(lambda r:local_path(r.url)==f"/api/user/{target['id']}/preview" and r.request.method=='POST') as issued:
            row.get_by_role('button',name=LANG_VIEW).click()
        returned=issued.value.json().get('data') or {}
        page.wait_for_url(lambda u:local_path(u)=='/profile')
        banner=page.get_by_role('button',name=LANG_EXIT).locator('..')
        banner.wait_for(state='visible')
        banner_text=banner.inner_text()
        ev.check('selected preview profile and read-only banner',returned.get('target',{}).get('id')==target['id'] and
                 s.ACCOUNTS[role] in banner_text and LANG_RO.search(banner_text) is not None,
                 target=role,target_id=target['id'],path=local_path(page.url))
        banner.screenshot(path=str(shots / ('preview-'+role+'.png')))
        with page.expect_response(lambda r:local_path(r.url)=='/api/user/aff') as affiliate:
            go_menu(page,'/wallet')
        result=affiliate.value.json()
        ev.check('wallet opened as target and read target invitation',result.get('success') is True and bool(result.get('data'))==(role=='b'),
                 target=role,path=local_path(page.url),invitation_blank=not bool(result.get('data')))
        page.get_by_role('button',name=LANG_EXIT).click()
        page.wait_for_url(lambda u:local_path(u) in ('/dashboard', '/dashboard/overview'),wait_until='domcontentloaded')
        ev.check('exit preview returned dashboard', not page.get_by_role('button',name=LANG_EXIT).is_visible(),target=role,path=local_path(page.url))
        # Normal navigation to Profile triggers a self read after the preview cache clears.
        with page.expect_response(lambda r:local_path(r.url) in ('/api/user/self','/api/user/auth/refresh') and r.status==200) as identity:
            page.goto(origin+'/profile',wait_until='domcontentloaded')
        dto=identity.value.json().get('data',{})
        answer=dto.get('user') or dto
        ev.check('post-exit browser self is original Root', answer.get('id')==root_id and answer.get('role')==100,
                 user_id=answer.get('id'),role=answer.get('role'))
    page.close()


def browser_permissions(browser, origin, private, ev, context_factory, shots, require_proof):
    # A different browser context per identity preserves independent cookies and cached UI state.
    root=s.Session(origin,ev,'r2').login(private['passwords']['r2'],100)
    d1=s.Session(origin,ev,'d1').login(private['passwords']['d1'],5)
    contexts={key:context_factory(browser) for key in ('d1','d2')}
    pages={key:context.new_page() for key,context in contexts.items()}
    for key,page in pages.items():
        page.set_default_timeout(45000)
        signin(page,origin,key,private,ev)
    control_context=context_factory(browser)
    control=control_context.new_page()
    control.set_default_timeout(45000)
    signin(control,origin,'admin',private,ev)
    control.goto(origin+'/profile',wait_until='domcontentloaded')
    go_menu(control,'/redemption-codes')
    control.get_by_role('heading',name=LANG_CATALOG).wait_for(state='visible')
    control.get_by_role('button',name=LANG_CREATE).wait_for(state='visible')
    ev.check('role 10 reaches redemption screen through a real menu and sees Create Code',
             local_path(control.url)=='/redemption-codes' and control.get_by_role('button',name=LANG_CREATE).is_enabled(),
             actor='admin',role=10,path=local_path(control.url))
    control.get_by_role('heading',name=LANG_CATALOG).screenshot(path=str(shots/'redemption-control.png'))
    control_context.close()
    steps=[('none',False,False),('read',True,False),('write',True,True),('revoked',False,False)]
    for label,read,write in steps:
        if label!='none':
            apply_permissions(root,d1,{'redemption':{'read':read,'write':write}},'browser permission stage '+label, password=private['passwords'][root.actor], require_proof=require_proof)
        for role,page in pages.items():
            expected_read=read if role=='d1' else True
            expected_write=write if role=='d1' else False
            # Reload a normal profile so the browser receives the refreshed operator and its capabilities.
            # The profile uses the root navigation rather than a feature-specific nested menu.
            # Both first-party hydration routes carry the same dashboard user. The UI can use either.
            with page.expect_response(lambda response:local_path(response.url) in ('/api/user/self','/api/user/auth/refresh') and response.status==200) as fresh_identity:
                page.goto(origin+'/profile',wait_until='domcontentloaded')
            self_response=fresh_identity.value.json()
            dto=self_response.get('data') or {}
            user=dto.get('user') or dto
            capability=user.get('permissions',{}).get('admin_permissions',{}).get('redemption',{})
            ev.check('browser has current operator capabilities '+label,
                     user.get('role')==5 and bool(capability.get('read'))==expected_read and
                     bool(capability.get('write'))==expected_write,actor=role,stage=label,
                     read=bool(capability.get('read')),write=bool(capability.get('write')))
            page.locator('a[href="/wallet"]:visible').first.wait_for(state='visible')
            menu=page.locator('a[href="/redemption-codes"],a[href="/redemption-codes/"]')
            visible_links=[link for link in menu.all() if link.is_visible()]
            visible_menu=bool(visible_links)
            ev.check('redemption navigation respects permissions '+label,visible_menu==expected_read,stop=False,
                     actor=role,stage=label,menu_visible=visible_menu,expected=expected_read)
            if visible_menu:
                if role == 'd1' and label == 'read':
                    visible_links[0].screenshot(path=str(shots/'delegate-read-menu.png'))
                visible_links[0].click()
                page.wait_for_url(lambda address:local_path(address) in ('/redemption-codes','/403'),wait_until='domcontentloaded')
                # SPA navigation may briefly display the requested URL before its guard redirects.
                # Wait for the rendered screen, record the destination, then independently test a full reload.
                catalog_title=page.get_by_role('heading',name=LANG_CATALOG)
                forbidden_title=page.get_by_role('heading',name='403',exact=True)
                catalog_title.or_(forbidden_title).first.wait_for(state='visible')
                clicked_path=local_path(page.url)
                opened=clicked_path=='/redemption-codes' and catalog_title.is_visible()
                ev.check('visible redemption menu click reaches authorized screen '+label,opened==expected_read,stop=False,
                         actor=role,stage=label,actual_path=clicked_path,page_access=opened,expected=expected_read)
                if role == 'd1' and label == 'read':
                    catalog_title.or_(forbidden_title).first.screenshot(path=str(shots/'delegate-read-menu-destination.png'))
            # Also confirm actual direct-route behavior independently of the menu and URL fragments.
            page.goto(origin+'/redemption-codes',wait_until='domcontentloaded')
            heading=page.get_by_role('heading',name=LANG_CATALOG)
            forbidden_title=page.get_by_role('heading',name='403',exact=True)
            heading.or_(forbidden_title).first.wait_for(state='visible')
            path=local_path(page.url)
            present=path=='/redemption-codes' and heading.is_visible()
            if role=='d1' and label=='read' and path=='/403':
                forbidden=page.get_by_role('heading').first
                if forbidden.is_visible():
                    forbidden.screenshot(path=str(shots/'delegate-denied.png'))
            create=page.get_by_role('button',name=LANG_CREATE)
            has_create=any(btn.is_visible() and btn.is_enabled() for btn in create.all())
            ev.check('direct redemption page respects permissions '+label,present==expected_read,stop=False,
                     actor=role,stage=label,actual_path=path,page_access=present,expected=expected_read)
            ev.check('create-code action respects permissions '+label,has_create==expected_write,stop=False,
                     actor=role,stage=label,actual_path=path,create_action=has_create,expected=expected_write)
    for ctx in contexts.values():
        ctx.close()
    root.logout(); d1.logout()


def browser_wallet(context, origin, private, keys, ev, shots):
    page = context.new_page()
    page.set_default_timeout(45000)
    signin(page, origin, 'a', private, ev)
    actor = s.Session(origin, ev, 'a').login(private['passwords']['a'], 1)
    original = subscriptions(actor, 'browser wallet original subscriptions')
    wallet = balances(actor, 'browser wallet original balance')
    catalog = s.get_data(actor, 'browser wallet current plan', '/api/subscription/plans')[0]['plan']
    actor.call('browser wallet ordinary purchase cap enforced', 'POST', '/api/subscription/balance/pay', {'plan_id': catalog['id']}, expect='denied')
    ev.check('browser wallet input has modified plan and existing paid instance',
             catalog['total_amount'] == 9999 and catalog['max_purchase_per_user'] == 1 and len(original) == 1)
    go_menu(page, '/wallet')
    field = page.locator('#redemption-code')
    field.fill(keys['old_subscription'][0])
    with page.expect_response(lambda r: local_path(r.url) == s.REDEEM and r.request.method == 'POST') as redeemed:
        page.get_by_role('button', name=re.compile('^Redeem$|^兑换$')).click()
    response = redeemed.value.json()
    page.get_by_text(re.compile('Subscription purchased successfully|订阅购买成功|订阅开通成功'), exact=True).wait_for(state='visible')
    gained = [row for row in subscriptions(actor, 'browser wallet refreshed subscriptions') if row['id'] not in {item['id'] for item in original}]
    ev.check('production wallet reports subscription success with zero quota response',
             response.get('success') is True and response.get('data') == 0 and len(gained) == 1)
    reward = gained[0]
    ev.check('browser code grants original snapshot without a wallet credit',
             reward['source'] == 'redemption' and reward['amount_total'] == 4321 and
             reward['end_time'] - reward['start_time'] == 259200 and balances(actor, 'browser wallet balance after code') == wallet,
             instance_delta=len(gained), wallet_delta=0, awarded_quota=reward['amount_total'])
    item = page.get_by_text(re.compile(r'(?:Subscription|订阅) #' + str(reward['id']) + r'$'))
    item.wait_for(state='visible')
    ev.check('redeemed subscription is visible in the normal wallet list', item.is_visible(), subscription_id=reward['id'])
    item.screenshot(path=str(shots / 'redeemed-subscription.png'))
    field.fill(keys['old_subscription'][0])
    with page.expect_response(lambda r: local_path(r.url) == s.REDEEM and r.request.method == 'POST') as repeated:
        page.get_by_role('button', name=re.compile('^Redeem$|^兑换$')).click()
    ev.check('browser repeated redemption cannot grant another subscription',
             repeated.value.json().get('success') is False and len(subscriptions(actor, 'browser wallet after repeat')) == len(original) + 1)
    actor.logout()
    page.close()


def run():
    parser=argparse.ArgumentParser()
    parser.add_argument('--exe',type=Path,required=True)
    parser.add_argument('--fixture',type=Path,default=s.HOME/'fixture')
    parser.add_argument('--kind',choices=['baseline','upgrade'],default='baseline')
    parser.add_argument('--name',required=True)
    parser.add_argument('--subset',choices=['both','preview','permissions','wallet','model-logs'],default='both')
    args=parser.parse_args()
    fixture=s.inside_home(args.fixture)
    folder=s.inside_home(s.HOME/args.name); folder.mkdir()
    shots=folder/'screenshots'; shots.mkdir()
    hidden=folder/'private'; hidden.mkdir()
    temp=hidden/'tmp'; temp.mkdir()
    # Let the browser tools make temporary profiles, traces and disposable downloads only under this run.
    for name in ('TEMP','TMP','TMPDIR'):
        os.environ[name]=str(temp)
    from playwright.sync_api import sync_playwright
    local_browsers=Path(os.environ.get('LOCALAPPDATA',''))/'ms-playwright'
    headless=sorted(local_browsers.glob('chromium_headless_shell-*/chrome-headless-shell-win64/chrome-headless-shell.exe'))
    fallback=headless[-1] if headless else Path(r'C:\Program Files\Google\Chrome\Application\chrome.exe')
    browser_exe=Path(os.environ.get('SCENARIO_CHROME',str(fallback))).resolve(strict=True)
    exe=args.exe.resolve(strict=True)
    ev=s.Evidence(folder)
    runtime=hidden/'runtime'; runtime.mkdir()
    private=json.loads((fixture/'private/credentials.json').read_text(encoding='utf-8-sig'))
    src=fixture/(args.kind+'-input.sqlite'); work=runtime/'gateway.db'
    input_hash=s.copy_closed_database(src,work)
    manifest=json.loads((fixture/'snapshot-ready.json').read_text(encoding='utf-8-sig'))
    ev.check('browser input matches sealed digest',input_hash==manifest['closed_databases'][src.name])
    before=s.collect_state(work)
    keys=s.private_business_keys(work,before) if args.subset == 'wallet' else None
    summary={'binary':str(exe),'binary_sha256':s.file_sha(exe),'started_utc':s.now_utc(),'input_sha256':input_hash,'groups':{},'external_requests_intercepted':0}
    try:
        with s.gateway(exe,runtime,private,ev) as origin, sync_playwright() as pw:
            env=os.environ.copy()
            env.update({'LOCALAPPDATA':str(temp),'APPDATA':str(temp),'TEMP':str(temp),'TMP':str(temp),'USERPROFILE':str(temp)})
            browser=pw.chromium.launch(executable_path=str(browser_exe),headless=True,env=env,
                                       downloads_path=str(temp),args=['--disable-background-networking','--disable-component-update',
                                       '--disable-sync','--no-first-run','--disable-crash-reporter',
                                       '--proxy-server=http://127.0.0.1:1','--proxy-bypass-list=localhost;127.0.0.1',
                                       '--disk-cache-dir='+str(temp/'chrome-cache')])
            summary['browser_version']=browser.version
            def make_context(target_browser):
                ctx=target_browser.new_context(viewport={'width':1536,'height':960}, locale='en-US',
                                               timezone_id='Asia/Shanghai',accept_downloads=False,service_workers='block')
                ctx.set_default_navigation_timeout(60000)
                # Avoid round-trips to Python for each local JS chunk; block only off-origin requests.
                foreign=re.compile(r'^https?://(?!'+re.escape(origin.split('://',1)[1])+r'(?:/|$))')
                ctx.route(foreign,lambda route:only_local(route,origin,summary))
                return ctx
            if args.subset in ('both','preview'):
                ctx=make_context(browser)
                try:
                    browser_preview(ctx,origin,private,before,ev,shots)
                    summary['groups']['preview']='pass'
                except Exception as exc:
                    (hidden/'preview-debug.log').write_text(str(exc),encoding='utf-8')
                    summary['groups']['preview']='fail'
                    ev.check('browser preview incomplete',False,stop=False,error_class=type(exc).__name__,details=safe_diagnostics(ctx))
                finally:
                    ctx.close()
            if args.subset in ('both','permissions'):
                try:
                    initial_failures=ev.failures
                    browser_permissions(browser,origin,private,ev,make_context,shots,args.kind=='upgrade')
                    summary['groups']['permissions']='pass' if initial_failures==ev.failures else 'fail'
                except Exception as exc:
                    (hidden/'permissions-debug.log').write_text(str(exc),encoding='utf-8')
                    summary['groups']['permissions']='fail'
                    ev.check('browser permission sequence incomplete',False,stop=False,error_class=type(exc).__name__)
            if args.subset == 'wallet':
                ctx = make_context(browser)
                try:
                    browser_wallet(ctx, origin, private, keys, ev, shots)
                    summary['groups']['wallet'] = 'pass'
                except Exception as exc:
                    (hidden/'wallet-debug.log').write_text(str(exc), encoding='utf-8')
                    summary['groups']['wallet'] = 'fail'
                    ev.check('browser wallet sequence incomplete', False, stop=False, error_class=type(exc).__name__)
                finally:
                    ctx.close()
            if args.subset == 'model-logs':
                from model_logs import observe
                failures = ev.failures
                try:
                    observe(browser, make_context, origin, private, manifest['samples'], ev, args.kind == 'upgrade')
                finally:
                    summary['groups']['model-logs'] = 'pass' if failures == ev.failures else 'fail'
            browser.close()
        s.prepare_closed_db(work,ev)
        after=s.collect_state(work)
        if args.subset in ('both','preview','permissions'):
            ev.check('A blank invitation survives actual browser preview',next(r['invite_blank'] for r in after['users'] if r['username']==s.ACCOUNTS['a'])==1)
            ev.check('read-only preview leaves balances and awards unchanged',before['users']==after['users'] and before['subscriptions']==after['subscriptions'] and before['results']==after['results'])
        ev.check('browser source remained identical',s.file_sha(src)==input_hash)
    except Exception as exc:
        ev.check('browser infrastructure error',False,stop=False,error_class=type(exc).__name__)
        (hidden/'browser-debug.log').write_text(str(exc),encoding='utf-8')
        raise
    finally:
        summary.update({'checks':ev.count,'failures':ev.failures,'ended_utc':s.now_utc()})
        s.json_file(folder/'summary.json',summary)
        print(json.dumps({'checks':ev.count,'failures':ev.failures,'groups':summary['groups']}))
    return int(ev.failures>0)


def safe_diagnostics(ctx):
    # No HTML, body text, form data, account identifiers, or token values are recorded.
    result=[]
    for page in ctx.pages:
        try:
            result.append({'path':local_path(page.url),'forms':page.locator('form').count(),
                           'has_username':page.locator('input[name=username]').count(),
                           'has_users_link':page.locator('a[href="/users"]').count(),
                           'has_wallet_link':page.locator('a[href="/wallet"]').count(),
                           'has_exit':page.get_by_role('button',name=LANG_EXIT).count()})
        except Exception:
            pass
    return result

if __name__=='__main__':
    try:
        sys.exit(run())
    except Exception as exc:
        print(str(exc) if isinstance(exc,s.ScenarioError) else type(exc).__name__,file=sys.stderr)
        sys.exit(1)
