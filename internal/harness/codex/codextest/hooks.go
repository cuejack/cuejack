package codextest

import (
	"os"
	"path/filepath"
	"testing"
)

// hooksServer is a `codex` whose app-server lists the one-line hook groups of
// $CODEX_HOME/config.toml and keeps their trust there, as Codex does. It logs each
// method in CODEX_HOOKS_LOG and its pid in CODEX_HOOKS_LOG.pid. CODEX_HOOKS says what
// goes wrong: old (no hooks/list), hang, refuse (the write fails), forget (the write
// says ok and does nothing), errors (the list has one), or, of the Stop hook, reshape
// (another tool), project (another layer), elsewhere (another file) and missing (not
// listed). change edits a hook's input for the list alone, and changed leaves it so.
const hooksServer = `#!/usr/bin/env python3
import hashlib, json, os, re, sys, time
if sys.argv[1:] == ['--version']: print('codex-cli 0.180.0'); sys.exit()
if sys.argv[1:] == ['login', 'status']: print('Logged in', file=sys.stderr); sys.exit()
assert sys.argv[1:] == ['app-server'], sys.argv
path, mode, log = os.environ['CODEX_HOME'] + '/config.toml', os.environ.get('CODEX_HOOKS'), os.environ['CODEX_HOOKS_LOG']
open(log + '.pid', 'w').write(str(os.getpid()))
ENTRY = r'\n?\[hooks\.state\.(".*")\]\n((?:\w+ = .*\n)*)'
def hooks():
 text, out, seen = open(path).read(), [], {}
 state = {json.loads(k): body for k, body in re.findall(ENTRY, text)}
 for event, h in re.findall(r'\[\[hooks\.(\w+)\]\]\nhooks = \[\{ (.*) \}\]', text):
  get = lambda name, default: json.loads((re.findall(r'\b' + name + r' = ("(?:[^"\\]|\\.)*"|\w+)', h) or [json.dumps(default)])[0])
  snake = re.sub(r'(?<!^)([A-Z])', r'_\1', event).lower()
  n = seen[event] = seen.get(event, -1) + 1
  key, hash = '%s:%s:%d:0' % (path, snake, n), 'sha256:' + hashlib.sha256((event + h).encode()).hexdigest()
  body = state.get(key, '')
  hook = {'key': key, 'eventName': event[0].lower() + event[1:], 'timeoutSec': get('timeout', 600), 'matcher': None, 'statusMessage': None,
   'additionalContextLimit': None, 'sourcePath': path, 'source': 'user', 'isManaged': False, 'enabled': 'enabled = false' not in body, 'currentHash': hash,
   'trustStatus': 'trusted' if hash in body else 'modified' if 'trusted_hash' in body else 'untrusted'}
  if get('type', '') == 'command': hook.update(handlerType='command', command=get('command', ''), **{'async': get('async', False)})
  else: hook.update(handlerType='mcpTool', server=get('server', ''), tool=get('tool', ''))
  if event == 'Stop':
   if mode == 'missing': continue
   hook.update({'reshape': {'tool': 'other'}, 'project': {'source': 'project'}, 'elsewhere': {'sourcePath': __file__}}.get(mode, {}))
  out.append(hook)
 return out
def write(edits):
 text = open(path).read()
 for e in edits:
  key = re.fullmatch(r'hooks\.state\.(".*")\.trusted_hash', e['keyPath'])[1]
  old = [m for m in re.finditer(ENTRY, text) if m[1] == key]
  line = 'trusted_hash = "%s"\n' % e['value']
  if old: text = text.replace(old[0][0], '\n[hooks.state.%s]\n%s%s' % (key, re.sub('trusted_hash.*\n', '', old[0][2]), line))
  else: text += '\n[hooks.state.%s]\n%s' % (key, line)
 open(path, 'w').write(text)
for line in sys.stdin:
 r = json.loads(line)
 open(log, 'a').write(r['method'] + '\n')
 if 'id' not in r: continue
 answer = {'result': {}}
 if r['method'] == 'hooks/list':
  if mode == 'hang': time.sleep(60)
  was = open(path).read()
  if mode in ('change', 'changed'): open(path, 'w').write(was.replace('turn_id = "', 'turn_id = "x', 1))
  answer = {'result': {'data': [{'cwd': r['params']['cwds'][0], 'hooks': hooks(), 'errors': [{'message': 'x'}] if mode == 'errors' else []}]}}
  if mode == 'change': open(path, 'w').write(was)
  if mode == 'old': answer = {'error': {'code': -32601, 'message': 'unknown method'}}
 elif r['method'] == 'config/batchWrite':
  if mode == 'refuse': answer = {'error': {'code': -32600, 'message': 'managed config'}}
  elif mode != 'forget': write(r['params']['edits'])
 elif r['method'] != 'initialize': answer = {'error': {'code': -32601, 'message': 'unknown method'}}
 print(json.dumps(dict(answer, id=r['id'])), flush=True)
`

// HooksCodex is the path of the hooksServer, which is not on PATH.
func HooksCodex(t *testing.T) string {
	t.Helper()
	bin := filepath.Join(t.TempDir(), "codex")
	if err := os.WriteFile(bin, []byte(hooksServer), 0o700); err != nil {
		t.Fatal(err)
	}
	t.Setenv("CODEX_HOOKS_LOG", filepath.Join(filepath.Dir(bin), "log"))
	return bin
}

// Hooks puts the hooksServer first on PATH and returns its log.
func Hooks(t *testing.T) (log string) {
	t.Helper()
	bin := HooksCodex(t)
	t.Setenv("PATH", filepath.Dir(bin)+string(os.PathListSeparator)+os.Getenv("PATH"))
	return filepath.Join(filepath.Dir(bin), "log")
}
