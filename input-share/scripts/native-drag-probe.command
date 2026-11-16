#!/bin/zsh
set -euo pipefail
probe_script_dir="$(cd "$(dirname "$0")" && pwd)"
probe_app="${1:-$probe_script_dir/Mac Windows Input Share.app}"
probe_dir="$(mktemp -d "${TMPDIR:-/tmp}/mactab-g0.XXXXXX")"
mkdir -p "$probe_dir/source" "$probe_dir/destination"
printf 'Input Share G0 fixture\n' > "$probe_dir/source/input-share-g0.txt"
open "$probe_dir/source" "$probe_dir/destination"
print 'Finder 파일을 G0 영역으로 드래그한 뒤, 체크박스를 켜고 버튼 유지 인계를 시험하세요.'
print '버튼을 한 번만 놓아 destination 폴더에 복사되는지 확인하세요. 로컬 AppKit 검사입니다.'
"$probe_app/Contents/MacOS/MacTabInputShare" --native-drag-probe --probe-folder "$probe_dir" 2>&1 | tee "$probe_dir/probe.log"
if [[ -f "$probe_dir/destination/input-share-g0.txt" ]] && cmp -s "$probe_dir/source/input-share-g0.txt" "$probe_dir/destination/input-share-g0.txt"; then
    print 'PASS: local fixture copy and original preservation'
else
    print '로컬 인계 성공이 확인되지 않았습니다. G0 통과가 아닙니다.'
fi
print "검증 파일과 로그: $probe_dir"
