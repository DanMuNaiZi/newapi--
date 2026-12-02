"""Compare two replay.py outputs without exposing raw SQLite fields or authentication artifacts."""
import argparse
import json
from pathlib import Path
import sys

from scenario import HOME, inside_home, json_file


def read(folder, name):
    return json.loads((folder/name).read_text(encoding='utf-8-sig'))


def run():
    parser=argparse.ArgumentParser()
    parser.add_argument('--old',required=True)
    parser.add_argument('--new',required=True)
    parser.add_argument('--out',required=True)
    args=parser.parse_args()
    old=inside_home(HOME/args.old)
    new=inside_home(HOME/args.new)
    out=inside_home(HOME/args.out)
    if out.exists():
        raise SystemExit('Comparison output exists. Use a new name.')
    outputs=[read(folder,'summary.json') for folder in (old,new)]
    old_after,new_after=[read(folder,'after.json') for folder in (old,new)]
    sections={key:{'equal':old_after.get(key)==new_after.get(key),
                   'old_rows':len(old_after.get(key,[])), 'new_rows':len(new_after.get(key,[]))}
              for key in sorted(set(old_after) | set(new_after))}
    before_equal=read(old,'before.json')==read(new,'before.json')
    same_input=outputs[0]['input_sha256']==outputs[1]['input_sha256']
    group_names=set(outputs[0]['groups']) | set(outputs[1]['groups'])
    groups={group:{'old':outputs[0]['groups'].get(group),'new':outputs[1]['groups'].get(group)} for group in sorted(group_names)}
    passed=(same_input and before_equal and all(s['equal'] for s in sections.values()) and
            all(s['failures']==0 for s in outputs) and all(set(s.values())=={'pass'} for s in groups.values()))
    result={'pass':passed,'same_input_digest':same_input,'input_sha256':outputs[0]['input_sha256'],
            'same_initial_projection':before_equal,'checks':[o['checks'] for o in outputs],
            'groups':groups,'after_sections':sections,'old_binary_sha256':outputs[0]['binary_sha256'],
            'new_binary_sha256':outputs[1]['binary_sha256']}
    json_file(out,result)
    print(json.dumps({'pass':passed,'checks':result['checks'],'same_after_sections':sum(v['equal'] for v in sections.values()),'sections':len(sections)}))
    return int(not passed)

if __name__=='__main__':
    sys.exit(run())
