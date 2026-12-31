"""End-to-end smoke test of the daemon, session hosts, executor bridge and the
originator MCP server.

Runs the real bin/cuejack (daemon serve, __host, mcp --executor, mcp
--originator) against the fake ACP
agent (the host package's test binary, bin/fake-acp) in temporary state. It
never touches ~/.cuejack and never runs a real harness.
"""
import datetime
import importlib.util
import json
import os
import shutil
import signal
import socket
import subprocess
import tempfile
import time
from pathlib import Path

repo = Path(__file__).resolve().parents[1]
# Outside the heavy lane, smoke runs itself again in it.
_spec = importlib.util.spec_from_file_location('heavy_lane', repo / 'scripts/heavy_lane.py')
_lane = importlib.util.module_from_spec(_spec)
_spec.loader.exec_module(_lane)
_lane.take()
cuejack = str(repo / 'bin/cuejack')
fake = str(repo / 'bin/fake-acp')
root = Path(tempfile.mkdtemp(prefix='cj-smoke-', dir='/tmp'))
# Isolation by construction: every process smoke starts sees a temporary HOME,
# CLAUDE_CONFIG_DIR and CODEX_HOME, and stub claude, codex, agy, launchctl,
# systemctl, loginctl, npm and caffeinate executables first on PATH that fail loudly (as internal/testenv does for Go tests);
# the daemon runs caffeinate by absolute path, so CUEJACK_CAFFEINATE names its stub.
MARKER = 'real harness binary invoked in test'
stubs, home = root / 'stub-bin', root / 'home'
for d in (stubs, home / '.claude', home / '.codex'):
    d.mkdir(parents=True)
for name in ('claude', 'codex', 'agy', 'launchctl', 'systemctl', 'loginctl', 'npm', 'caffeinate'):
    (stubs / name).write_text(f'#!/bin/sh\necho "{MARKER}: {name} $*" >&2\nexit 97\n')
    (stubs / name).chmod(0o755)
# The fake agents and their children record their identity in `owned`
# (internal/testenv.Record); hosts journal theirs in host_started.
owned = root / 'owned'
# Nothing an executor session leaves in the environment reaches the daemon,
# its hosts or adapters (as internal/testenv.Inherited): CUEJACK_ROLE=executor
# would refuse delegations as nested, CUEJACK_SERVICE would resolve the
# owner's login shell, CODEX_PATH and CLAUDE_CODE_EXECUTABLE would point an
# adapter at a real harness binary, CLAUDE_CODE_DISABLE_ADVISOR_TOOL would
# leak an executor's settings, and the last two name the session whose shell runs smoke.
# git's repository-local variables (GIT_DIR, GIT_WORK_TREE, …, by git's own
# list; a ceiling cannot override them) would send smoke's git commands to
# another repository (testenv.R57). An XDG_ variable goes before HOME (testenv.R4).
repo_env = subprocess.run(['git', 'rev-parse', '--local-env-vars'], check=True, capture_output=True, text=True,
                          env={k: v for k, v in os.environ.items() if not k.startswith('GIT_')}).stdout.split()
for name in list(os.environ):
    if name.startswith(('CUEJACK_', 'XDG_')) or name in ('CODEX_PATH', 'CLAUDE_CODE_EXECUTABLE', 'CLAUDE_CODE_DISABLE_ADVISOR_TOOL',
                                                'CLAUDE_CODE_SESSION_ID', 'CODEX_THREAD_ID') or name in repo_env:
        del os.environ[name]
os.environ.update(HOME=str(home), CLAUDE_CONFIG_DIR=str(home / '.claude'), CODEX_HOME=str(home / '.codex'),
                  PATH=str(stubs) + os.pathsep + os.environ['PATH'], CUEJACK_TEST_OWNED=str(owned),
                  CUEJACK_CAFFEINATE=str(stubs / 'caffeinate'), GIT_CEILING_DIRECTORIES=str(root))
# GIT_CEILING_DIRECTORIES stops git's repository search at root, the parent
# of every directory smoke makes, so a stray repository in /tmp (such as an empty
# /tmp/.git) cannot make one part of a repository. Smoke puts
# a stray empty one in root itself: the plain directory step below shows that
# git still does not see it, and the work repository is still found.
subprocess.run(['git', 'init', '-q', str(root)], check=True, capture_output=True)
# The real binary enables public price refresh by default. Hold a loopback
# port without listening. There is no proxy to forward requests, and no
# process can bind this port while the fixture holds it. Only this test's children inherit it.
deny_proxy = socket.socket()
deny_proxy.bind(('127.0.0.1', 0))
deny_url = f'http://127.0.0.1:{deny_proxy.getsockname()[1]}'
os.environ.update(HTTPS_PROXY=deny_url, HTTP_PROXY=deny_url,
                  NO_PROXY='127.0.0.1,localhost,::1')
state, work, agent = root / 'state', root / 'work', root / 'agent'
for d in (work, agent):
    d.mkdir()
# The work directory is a repository, so delegations get worktrees by default.
git = ['git', '-C', str(work), '-c', 'user.name=smoke', '-c', 'user.email=smoke@invalid', '-c', 'commit.gpgsign=false']
(work / 'README').write_text('smoke\n')
for args in (['init', '-q', '-b', 'main'], ['add', 'README'], ['commit', '-q', '-m', 'init']):
    subprocess.run(git + args, check=True, capture_output=True)
profiles = root / 'profiles.json'
fake_adapter = {'command': [fake], 'env': {'CUEJACK_HOST_TEST_ROLE': 'agent', 'FAKE_ACP_STATE': str(agent)}}
# The claude provider runs the fake agent too, so discovery reads its catalog; nothing runs its path but a version read.
profiles.write_text(json.dumps({
    'providers': {'claude': {'path': '/bin/sh', 'adapter': fake_adapter, 'modes': ['default', 'plan']}},
    'profiles': [{'name': 'fake', 'purpose': 'smoke fixture', 'adapter': fake_adapter}],
}))


def identity(pid):
    """The group and start time of pid now, or None. The start is RFC 3339
    UTC, read in the C locale and UTC, as host.Proc records it."""
    p = subprocess.run(['/bin/ps', '-o', 'pid=,pgid=,lstart=', '-p', str(pid)], capture_output=True, text=True,
                       env={**os.environ, 'LC_ALL': 'C', 'TZ': 'UTC0'})
    f = p.stdout.split()
    if len(f) < 3 or f[0] != str(pid):
        return None
    start = datetime.datetime.strptime(' '.join(f[2:]), '%a %b %d %H:%M:%S %Y')
    return int(f[1]), start.strftime('%Y-%m-%dT%H:%M:%SZ')


def recorded():
    """Every process this run's processes recorded about themselves, hosts first."""
    procs = []
    for journal in sorted((state / 'hosts').glob('*/journal.jsonl')):
        for line in journal.read_text().splitlines():
            try:
                r = json.loads(line)
            except ValueError:
                continue  # a torn final line
            if r['type'] == 'host_started':
                procs.append((r['data']['pid'], r['data'].get('pgid', 0), r['data'].get('start', '')))
    if owned.exists():
        procs += [(o['pid'], o['pgid'], o['start']) for o in map(json.loads, owned.read_text().splitlines())]
    return procs


def kill_recorded():
    """SIGKILL each recorded process, and the group it leads, only while its
    group and start time still match the record (as host.SignalIdentified)."""
    for pid, pgid, start in recorded():
        if not start or identity(pid) != (pgid, start):
            continue
        try:
            if pgid == pid:
                os.killpg(pid, signal.SIGKILL)
            os.kill(pid, signal.SIGKILL)
        except ProcessLookupError:
            pass


def run(*args, ok=True):
    p = subprocess.run([cuejack, '--state-dir', str(state), *args, *(['--json'] if ok else [])],
                       capture_output=True, text=True, timeout=30)
    if ok and p.returncode != 0:
        raise AssertionError(f'{args}: {p.stderr}')
    if not ok:
        assert p.returncode != 0, f'{args} succeeded: {p.stdout}'
        return p.stderr
    return json.loads(p.stdout)


def serve():
    proc = subprocess.Popen([cuejack, '--state-dir', str(state), 'daemon', 'serve', '--profiles', str(profiles)],
                            stdout=subprocess.DEVNULL, stderr=open(root / 'daemon.log', 'a'))
    wait(lambda: subprocess.run([cuejack, '--state-dir', str(state), 'daemon', 'status'], capture_output=True).returncode == 0, 'daemon')
    return proc


def wait(check, what, timeout=20):
    deadline = time.time() + timeout
    while time.time() < deadline:
        value = check()
        if value:
            return value
        time.sleep(0.1)
    raise AssertionError(f'timed out waiting for {what}; daemon log:\n' + (root / 'daemon.log').read_text())


def task(tid):
    return run('task', 'show', '--originator', 'smoke', '--task', tid)


def until(tid, want):
    return wait(lambda: (t if '/'.join(filter(None, [(t := task(tid))['state'], t.get('reason')])) == want else None), f'{tid} {want}')


def delegate(brief, *extra, ok=True):
    return run('task', 'delegate', '--originator', 'smoke', '--brief', brief, *extra, ok=ok)


def notices():
    return run('inbox', 'list', '--originator', 'smoke')['notices']


def ack_all():
    pending = notices()
    if pending:
        run('inbox', 'ack', '--originator', 'smoke', *[a for n in pending for a in ('--notice', n['id'])])


class MCP:
    """A minimal MCP client speaking newline-delimited JSON-RPC to cuejack mcp."""

    def __init__(self, *mode, env=None):
        self.proc = subprocess.Popen([cuejack, '--state-dir', str(state), 'mcp', *mode], stdin=subprocess.PIPE,
                                     stdout=subprocess.PIPE, stderr=open(root / 'mcp.log', 'a'), text=True,
                                     env={**os.environ, **(env or {})})
        self.next = 0

    def request(self, method, params=None):
        self.next += 1
        self.proc.stdin.write(json.dumps({'jsonrpc': '2.0', 'id': self.next, 'method': method, 'params': params or {}}) + '\n')
        self.proc.stdin.flush()
        reply = json.loads(self.proc.stdout.readline())
        assert reply.get('id') == self.next and 'error' not in reply, reply
        return reply['result']

    def tool(self, name, **args):
        result = self.request('tools/call', {'name': name, 'arguments': args})
        assert not result.get('isError'), result
        return result['structuredContent']

    def close(self):
        self.proc.stdin.close()
        self.proc.wait(timeout=10)


daemon = serve()
try:
    # A report travels from the fake agent through the real bridge and host.
    first = delegate('fake:transcript fake:report smoke', '--profile', 'fake', '--cwd', str(work), '--key', 'smoke-1')
    again = delegate('fake:transcript fake:report smoke', '--profile', 'fake', '--cwd', str(work), '--key', 'smoke-1')
    assert again['taskId'] == first['taskId'], 'a repeated key created a second task'
    done = until(first['taskId'], 'completed')
    assert done['report']['summary'] == 'fake report' and done['report']['branch'] == 'fake/branch', done
    wt = done['workspace']
    assert wt['state'] == 'ready' and wt['branch'] == 'cuejack/' + wt['name'] and Path(wt['path']).is_dir(), wt
    assert str(state) in wt['path'], 'the worktree is not under the state directory'
    assert any(line.startswith('report: succeeded') for line in done['activity']), done['activity']
    # task watch prints a plain snapshot; --once exits after it.
    shown = subprocess.run([cuejack, '--state-dir', str(state), 'task', 'watch', '--originator', 'smoke', '--task', first['taskId'], '--once'],
                           capture_output=True, text=True, timeout=30)
    assert shown.returncode == 0 and 'completed' in shown.stdout and 'report: succeeded: fake report' in shown.stdout, shown
    # --full renders the transcript; the tool output's escape sequences never
    # reach the terminal.
    full = subprocess.run([cuejack, '--state-dir', str(state), 'task', 'watch', '--originator', 'smoke', '--task', first['taskId'], '--full', '--once'],
                          capture_output=True, text=True, timeout=30)
    assert full.returncode == 0, full
    for want in ('thinking\n  Considering the tests', 'assistant\n  Running the tests now.\n  Then I report.', '[x] Run the tests',
                 'tool [execute] Run tests (pending)\n  > command: go test ./...', '  | ok tests passedlink red\n  | end',
                 'report: succeeded\n  fake report'):
        assert want in full.stdout, (want, full.stdout)
    assert not any(c in full.stdout for c in '\x1b\x07\x9b'), full.stdout
    page = json.loads(subprocess.run([cuejack, '--state-dir', str(state), 'task', 'watch', '--originator', 'smoke', '--task', first['taskId'], '--full', '--once', '--json'],
                                     capture_output=True, text=True, timeout=30, check=True).stdout)
    assert any(l['entry']['kind'] == 'tool' and l['entry']['tool'].get('input') for l in page['snapshot']['lines']), page
    assert [n['kind'] for n in notices()] == ['result']
    ack_all()
    assert notices() == []
    assert run('task', 'accept', '--originator', 'smoke', '--task', first['taskId'])['report']['acceptedAt']
    # A reviewer works in the same workspace, with no new worktree.
    review = delegate('fake:report review', '--profile', 'fake', '--cwd', str(work), '--workspace', wt['name'])
    assert review['workspace']['id'] == wt['id'] and review['workspace']['path'] == wt['path'], review
    until(review['taskId'], 'completed')
    ack_all()
    listed = run('provider', 'list')
    caps = listed['profiles'][0]
    assert caps['available'] and 'loadSession' in json.dumps(caps['capabilities']), caps
    # A generic profile has no resolved mode.
    assert 'resolvedMode' not in caps, caps
    # The daemon read the claude provider's catalog at start, without a
    # prompt: models with descriptions and per-model efforts, labelled adapter.
    claude = wait(lambda: next((p for p in run('provider', 'list')['providers']
                                if p['name'] == 'claude' and p['adapter']['source'] == 'adapter'), None), 'the claude catalog')
    # Codex has no launch configuration here, so it shows its plugin's seed:
    # its modes with descriptions, the one that skips approvals marked.
    codex = next(p for p in listed['providers'] if p['name'] == 'codex')
    assert codex['adapter']['source'] == 'seed' and [m['id'] for m in codex['adapter']['modes'] if m.get('highPermission')] == ['agent-full-access'], codex
    # profile check loads the file as the daemon does.
    check = subprocess.run([cuejack, '--state-dir', str(state), 'profile', 'check', '--profiles', str(profiles)], capture_output=True, text=True, timeout=30)
    assert check.returncode == 0 and 'the profiles load' in check.stdout, check
    efforts = {m['id']: m['efforts'] for m in claude['adapter']['models']}
    assert efforts == {'fake-a': ['low', 'high'], 'fake-b': ['low', 'high', 'max'], 'fake-c': []}, claude
    assert claude['adapter']['probedAt'] and not claude['owner'].get('defaults'), claude
    # Cuejack always sets the mode: the Cuejack default (bypassPermissions)
    # lies outside the owner's modes here, so a modeless delegate is refused
    # until the owner sets a default in the daemon's settings.
    assert claude['defaultMode'] == {'mode': 'bypassPermissions', 'source': 'Cuejack default', 'highPermission': True}, claude
    assert 'cuejack admin settings --default-mode claude=MODE' in delegate('x', '--provider', 'claude', '--cwd', str(work), ok=False)
    run('admin', 'settings', '--default-mode', 'claude=default')
    claude = next(p for p in run('provider', 'list')['providers'] if p['name'] == 'claude')
    assert claude['defaultMode'] == {'mode': 'default', 'source': 'owner setting'}, claude
    # One delegate shape: a provider and a model. The catalog is advice: a
    # model it does not list goes to the session, which fails the task before
    # work naming the models it offers.
    unlisted = delegate('fake:report never', '--provider', 'claude', '--model', 'fake-q', '--cwd', str(work))
    summary = until(unlisted['taskId'], 'failed')['report']['summary']
    assert 'the session does not offer model "fake-q"; it offers: fake-a (Fake A fixture); fake-b (Fake B fixture)' in summary, summary
    by_provider = delegate('fake:report provider', '--provider', 'claude', '--model', 'fake-b', '--cwd', str(work))
    done = until(by_provider['taskId'], 'completed')
    assert done['provider'] == 'claude' and done['options']['context']['effective']['model'] == 'fake-b', done['options']
    assert by_provider['options']['context']['resolved']['mode'] == 'default' and by_provider['options']['context']['sources']['mode'] == 'owner setting', by_provider
    assert done['options']['context']['effective']['mode'] == 'default', done['options']
    # What the task ran with is its own record.
    assert done['options']['ran']['effective']['model'] == 'fake-b' and done['options']['ran']['sources']['model'] == 'call', done['options']
    ack_all()

    # Rework in the same context: an idle turn, then a message to the task.
    ctx = ['--context', first['contextId']]
    rework = delegate('just look around', *ctx, '--ref', first['taskId'])
    until(rework['taskId'], 'input-required/no-report')
    assert [n['kind'] for n in notices()] == ['idle']
    run('task', 'message', '--originator', 'smoke', '--task', rework['taskId'], '--text', 'fake:report now')
    until(rework['taskId'], 'completed')
    assert 'To continue, delegate with contextId' in run('task', 'message', '--originator', 'smoke', '--task', first['taskId'], '--text', 'more', ok=False)
    ack_all()

    # Outside a repository a task works in cwd, and the result says why.
    plain = root / 'plain'
    plain.mkdir()
    loose = delegate('fake:report loose', '--profile', 'fake', '--cwd', str(plain))
    assert loose['workspace']['kind'] == 'directory' and loose['workspace']['directoryWhy'] == 'cwd is not inside a git repository', loose
    until(loose['taskId'], 'completed')
    assert 'not inside a git repository' in delegate('x', '--profile', 'fake', '--cwd', str(plain), '--base', 'main', ok=False)
    # It works in a directory workspace: cwd itself, named after the agent.
    bare = delegate('fake:report bare', '--profile', 'fake', '--cwd', str(plain), '--no-worktree', '--name', '笔记')
    assert bare['workspace']['kind'] == 'directory' and bare['workspace']['path'] == str(plain) and bare['title'] == '笔记', bare
    until(bare['taskId'], 'completed')
    ack_all()

    # A workspace created first; the worker and the reviewer work in it.
    made = run('workspace', 'create', '登录修复', '--originator', 'smoke', '--cwd', str(work), '--branch', 'smoke/login')['workspace']
    assert made['state'] == 'pending' and made['branch'] == 'smoke/login' and made['title'] == '登录修复', made
    pair = [delegate('fake:report ' + n, '--profile', 'fake', '--cwd', str(work), '--workspace', '登录修复', '--name', n) for n in ('worker', 'reviewer')]
    for t in pair:
        until(t['taskId'], 'completed')
        assert task(t['taskId'])['workspace']['id'] == made['id'], t
    listed = run('workspace', 'list', '--originator', 'smoke')['workspaces']
    assert any(w['id'] == made['id'] and len(w['usedBy']) == 2 for w in listed), listed
    empty = run('workspace', 'create', 'unused', '--originator', 'smoke', '--cwd', str(work))['workspace']
    assert run('workspace', 'close', empty['id'], '--originator', 'smoke')['state'] == 'closed'
    ack_all()

    # An approval survives a daemon crash; the decision reaches the same turn.
    permit = delegate('fake:permit', '--profile', 'fake', '--cwd', str(work))
    until(permit['taskId'], 'input-required/approval')
    daemon.send_signal(signal.SIGKILL)
    daemon.wait()
    daemon = serve()
    pending = run('approval', 'list', '--originator', 'smoke')['approvals']
    # A list carries each request's size; one approval carries its body.
    assert len(pending) == 1 and 'request' not in pending[0] and pending[0]['requestBytes'] > 0, pending
    assert pending[0]['toolCall'].get('detail') == 'command: printf fixture > effect-fixture', pending
    shown = run('approval', 'show', '--originator', 'smoke', '--approval', pending[0]['approvalId'])
    assert 'effect-fixture' in json.dumps(shown['request']) and len(json.dumps(shown['request'], separators=(',', ':'))) <= pending[0]['requestBytes'] + 64, shown
    run('approval', 'decide', '--originator', 'smoke', '--approval', pending[0]['approvalId'], '--option', 'allow', '--reason', 'harmless fixture')
    until(permit['taskId'], 'input-required/no-report')
    assert (agent / 'prompts.log').read_text().count(permit['taskId']) == 1, 'a prompt was resent'
    run('task', 'cancel', '--originator', 'smoke', '--task', permit['taskId'], '--reason', 'done looking')
    until(permit['taskId'], 'canceled')

    # Uncertain execution waits for the owner; a message cannot clear it.
    lost = delegate('fake:crash-early', '--profile', 'fake', '--cwd', str(work))
    until(lost['taskId'], 'input-required/owner-resolution')
    assert 'conflict' in run('task', 'message', '--originator', 'smoke', '--task', lost['taskId'], '--text', 'go on', ok=False)
    run('task', 'cancel', '--originator', 'smoke', '--task', lost['taskId'], '--reason', 'give up')
    run('admin', 'resolve', '--task', lost['taskId'], '--generation', '0', '--reason', 'owner checked the process table', '--confirm-stopped')
    until(lost['taskId'], 'canceled')

    # A disabled profile keeps new work submitted.
    settings = run('admin', 'settings')
    run('admin', 'settings', '--disable', 'fake')
    held = delegate('fake:report held', *ctx)
    time.sleep(1)
    assert task(held['taskId'])['state'] == 'submitted'
    run('admin', 'settings', '--enable', 'fake')
    until(held['taskId'], 'completed')
    assert settings['revision'] == 1  # the default mode set above

    # An orchestrating agent delegates through the originator MCP server.
    agent_mcp = MCP('--originator', 'smoke-mcp')
    try:
        assert 'Delegate a task' in agent_mcp.request('initialize', {'protocolVersion': '2025-06-18'})['instructions']
        assert 'delegate' in [t['name'] for t in agent_mcp.request('tools/list')['tools']]
        providers = agent_mcp.tool('providers')
        assert [p['name'] for p in providers['providers']] == ['antigravity', 'claude', 'codex'] and providers['profiles'][0]['name'] == 'fake', providers
        sent = agent_mcp.tool('delegate', profile='fake', cwd=str(work), brief='fake:report via mcp')
        assert sent['key'] and sent['workspace']['branch'] == 'cuejack/fake-report-via-mcp', sent
        assert agent_mcp.tool('delegate', profile='fake', cwd=str(work), brief='fake:report via mcp', key=sent['key'])['taskId'] == sent['taskId']
        # A lost reply repeated without a key returns the original task.
        repeat = agent_mcp.tool('delegate', profile='fake', cwd=str(work), brief='fake:report via mcp')
        assert repeat['taskId'] == sent['taskId'] and repeat['deduplicated'], repeat
        digest = wait(lambda: agent_mcp.tool('notices', waitSeconds=5)['notices'], 'an MCP notice')
        assert [(n['taskId'], n['kind'], n['outcome']) for n in digest] == [(sent['taskId'], 'result', 'succeeded')], digest
        assert agent_mcp.tool('task', taskId=sent['taskId'], waitSeconds=1)['report']['summary'] == 'fake report'
        assert agent_mcp.tool('notices', ack=[n['id'] for n in digest])['notices'] == []
        assert agent_mcp.tool('accept', taskIds=[sent['taskId']])['tasks'][0]['outcome'] == 'accepted'
        # A repeat with close closes the context of the task accepted before.
        closed = agent_mcp.tool('accept', taskIds=[sent['taskId']], close=True)
        assert closed['tasks'][0]['outcome'] == 'alreadyAccepted' and closed['contexts'][0]['closed'], closed
    finally:
        agent_mcp.close()
    assert run('task', 'list', '--originator', 'smoke-mcp')['tasks'] == []  # accepted tasks leave the open view
    assert run('task', 'list', '--originator', 'smoke-mcp', '--all')['tasks'][0]['report']['acceptedAt']

    # An executor's question reaches its originator; the answer, checked
    # against the form, reaches the adapter, and the turn goes on.
    asker = MCP('--originator', 'smoke-ask')
    try:
        asker.request('initialize', {'protocolVersion': '2025-06-18'})
        asked = asker.tool('delegate', profile='fake', cwd=str(work), brief='fake:ask smoke question')
        digest = wait(lambda: [n for n in asker.tool('notices', waitSeconds=5)['notices'] if n['kind'] == 'question'], 'a question notice')
        qid = digest[0]['questionId']
        assert digest[0]['summary'] == 'Which color? Color. Choices: red, blue.', digest
        form = asker.tool('task', taskId=asked['taskId'])['question']
        assert form['questionId'] == qid, form
        assert [f['name'] for f in form['fields']] == ['question_0', 'question_0_custom'], form
        assert run('question', 'show', '--owner', '--question', qid)['mode'] == 'form'
        bad = asker.request('tools/call', {'name': 'respond', 'arguments': {'questionId': qid, 'content': {'question_0': 'green'}, 'reason': 'x'}})
        assert bad.get('isError') and 'is not a choice' in bad['content'][0]['text'], bad
        assert asker.tool('respond', questionId=qid, content={'question_0': 'red'}, reason='the brief says red')['action'] == 'accept'
        answers = agent / 'answers.log'
        wait(lambda: answers.exists() and '"question_0":"red"' in answers.read_text(), 'the answer at the adapter')
        wait(lambda: run('question', 'show', '--owner', '--question', qid)['state'] == 'answered', 'the answer in the ledger')
        asker.tool('cancel', taskId=asked['taskId'], reason='smoke done')
        wait(lambda: asker.tool('task', taskId=asked['taskId'])['state'] == 'canceled', 'the asking task to cancel')
        assert asker.tool('cancel', taskId=asked['taskId'], reason='smoke done', close=True)['context']['closed']
    finally:
        asker.close()

    # A bare --originator is the join mode: each conversation joins once and
    # passes its handle; a call without one is refused.
    desk = MCP('--originator')
    try:
        hello = desk.request('initialize', {'protocolVersion': '2025-11-25', 'clientInfo': {'name': 'claude-ai', 'version': '1'}})
        assert hello['instructions'].startswith('First call join'), hello
        assert [t['name'] for t in desk.request('tools/list')['tools']][:2] == ['join', 'leave']
        refused = desk.request('tools/call', {'name': 'tasks', 'arguments': {}})
        assert refused.get('isError') and 'Call join first' in refused['content'][0]['text'], refused
        join = {'name': 'join', 'arguments': {'name': 'desk', 'cwd': str(work), 'key': 'chat-1'}}
        joined = desk.request('tools/call', join)['structuredContent']
        assert joined['handle'].startswith('claude-desktop-') and desk.request('tools/call', join)['structuredContent']['handle'] == joined['handle'], joined
        assert desk.tool('notices', handle=joined['handle'])['notices'] == []
        assert desk.tool('leave', handle=joined['handle'])['state'] == 'left'
    finally:
        desk.close()

    # Inside an executor session (the host sets CUEJACK_ROLE and names the
    # session with CUEJACK_SESSION_INCARNATION; here, bare's session) the
    # originator server lists no tools and gives no instructions while nested
    # delegation is off; it reads the setting when it starts.
    spec = next(s for s in (json.loads(f.read_text()) for f in (state / 'hosts').glob('*/spec.json')) if s['cwd'] == str(plain))
    inside = {'CUEJACK_ROLE': 'executor', 'CUEJACK_SESSION_INCARNATION': spec['incarnation']}
    nested = MCP('--originator', 'smoke-nested', env=inside)
    try:
        hello = nested.request('initialize', {'protocolVersion': '2025-06-18', 'capabilities': {}, 'clientInfo': {'name': 'smoke'}})
        assert 'instructions' not in hello and nested.request('tools/list')['tools'] == [], hello
    finally:
        nested.close()
    run('admin', 'settings', '--nested-delegation', 'true')
    plain_server = MCP('--originator', 'smoke-catalog')
    try:
        catalog = sorted(t['name'] for t in plain_server.request('tools/list')['tools'])
    finally:
        plain_server.close()
    nested = MCP('--originator', 'smoke-nested', env=inside)
    try:
        # With nested delegation on, an executor's server lists the originator
        # catalog without the one tool that ends a notice's turn.
        listed = sorted(t['name'] for t in nested.request('tools/list')['tools'])
        assert 'no_reply_needed' in catalog and listed == [t for t in catalog if t != 'no_reply_needed'], (listed, catalog)
        assert nested.tool('tasks')['tasks'] == []
        # Turned off again, a running server refuses every call.
        run('admin', 'settings', '--nested-delegation', 'false')
        refused = nested.request('tools/call', {'name': 'delegate', 'arguments': {'profile': 'fake', 'cwd': str(work), 'brief': 'fake:report nested'}})
        assert refused.get('isError') and 'nested delegation is disabled' in refused['content'][0]['text'], refused
        assert run('task', 'list', '--originator', 'smoke-nested', '--all')['tasks'] == []
    finally:
        nested.close()

    # integrate codex edits only its own block of a temporary Codex config.
    codex_home = root / 'codex'
    codex_home.mkdir()
    original = '# mine\nmodel = "m"\n'
    (codex_home / 'config.toml').write_text(original)
    assert run('integrate', 'codex', '--codex-home', str(codex_home))['changed']
    assert not run('integrate', 'codex', '--codex-home', str(codex_home))['changed']
    status = run('integrate', 'status', '--client', 'codex', '--codex-home', str(codex_home))['codex']
    assert status['entry']['state'] == 'managed' and status['entry']['current'] and status['push'] == 'enabled', status
    assert 'no Codex app-server control socket' in status['appServer'], status
    run('integrate', 'codex', '--remove', '--codex-home', str(codex_home))
    # An accidental real-harness call fails loudly: claude on PATH is the stub.
    assert MARKER in run('integrate', 'status', '--client', 'claude')['claude']['error']
    assert MARKER in run('integrate', 'claude', ok=False)
    # Removal takes out the managed entry and keeps the owner's bytes and
    # the credential exclusions it added.
    after = (codex_home / 'config.toml').read_text()
    assert after.startswith(original) and 'mcp_servers' not in after and 'cuejack' not in after, after
    rest = after[len(original):]
    assert rest.startswith('\n[shell_environment_policy]\nexclude = [') and '"CLAUDE_CODE_OAUTH_TOKEN"' in rest and 'OPENAI_API_KEY' not in rest, rest

    # A malformed line is answered; an oversized one fails the server.
    framing = subprocess.run([cuejack, '--state-dir', str(state), 'mcp', '--originator', 'smoke-mcp'], capture_output=True, timeout=30,
                             input=b'not json\n' + b'{"jsonrpc":"2.0","id":1,"method":"ping","params":"' + b'x' * (16 << 20) + b'"}\n')
    replies = [json.loads(line) for line in framing.stdout.splitlines()]
    assert framing.returncode != 0 and [r['error']['code'] for r in replies] == [-32700, -32600], (framing.returncode, replies)

    # An idle relay stops at once on SIGTERM, and at the end of its input.
    idle = subprocess.Popen([cuejack, '--state-dir', str(state), 'mcp', '--originator', 'smoke-idle'], stdin=subprocess.PIPE,
                            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    time.sleep(0.5)
    idle.send_signal(signal.SIGTERM)
    assert idle.wait(timeout=3) == 0, 'the relay did not stop on SIGTERM'
    idle.stdin.close()
    ended = subprocess.run([cuejack, '--state-dir', str(state), 'mcp', '--originator', 'smoke-idle'], input=b'', capture_output=True, timeout=5)
    assert ended.returncode == 0 and ended.stdout == b'', ended

    # Closing every context stops every host.
    for c in {t['contextId'] for t in run('task', 'list', '--originator', 'smoke', '--all')['tasks']}:
        run('session', 'close', '--originator', 'smoke', '--context', c)
    hosts = list((state / 'hosts').iterdir())
    wait(lambda: all(not (h / 'host.sock').exists() for h in hosts), 'hosts to exit')
    # Clean worktrees are removed; their branches, at the base commit, are deleted.
    listed = [t for t in run('task', 'list', '--originator', 'smoke', '--all')['tasks'] if 'workspace' in t]
    with_worktree = [t for t in listed if t['workspace']['kind'] == 'worktree']
    wait(lambda: all(task(t['taskId'])['workspace']['state'] == 'removed' for t in with_worktree), 'worktree cleanup')
    # A directory workspace closes; its directory stays.
    wait(lambda: task(bare['taskId'])['workspace']['state'] == 'closed', 'directory workspace closed')
    assert plain.is_dir()
    branches = subprocess.run(git + ['branch', '--list', 'cuejack/*', 'smoke/*'], capture_output=True, text=True).stdout
    assert with_worktree and not any(t['workspace']['branch'] in branches for t in with_worktree), branches
    assert all(task(t['taskId'])['workspace']['detail'].endswith(' deleted') for t in with_worktree)
    print(f'Smoke passed: {len(run("task", "list", "--originator", "smoke", "--all")["tasks"])} tasks, {len(hosts)} executor sessions')
finally:
    daemon.send_signal(signal.SIGTERM)
    daemon.wait(timeout=10)
    kill_recorded()
    deny_proxy.close()
    shutil.rmtree(root, ignore_errors=True)
