#!/usr/bin/env python3
"""Build only this additive module. No package installs or existing MacTab build outputs."""
import argparse
import os
import platform
from pathlib import Path
import plistlib
import shutil
import subprocess
import zipfile

ROOT = Path(__file__).resolve().parents[1]
BUILD = ROOT / '.build'


def run(*args):
    subprocess.run([str(a) for a in args], check=True, cwd=ROOT)


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('--android-only', action='store_true')
    parser.add_argument('--test', action='store_true')
    parser.add_argument('--release', action='store_true')
    parser.add_argument('--desktop-only', action='store_true', help='Build the isolated Mac/Windows app; leave the Galaxy Tab helper untouched')
    parser.add_argument('--output-dir', type=Path)
    opt = parser.parse_args()
    if opt.desktop_only:
        build_desktop(opt)
        return
    sdk = Path(os.environ.get('ANDROID_HOME', Path.home() / 'Library/Android/sdk'))
    java = os.environ.get('JAVA_HOME')
    if not java:
        java = subprocess.check_output(['/usr/libexec/java_home'], text=True).strip()
    tools = sdk / 'build-tools/35.0.0'
    android = sdk / 'platforms/android-35/android.jar'
    for p in (tools / 'd8', android, Path(java) / 'bin/javac'):
        if not p.exists():
            raise SystemExit(f'Required existing tool missing: {p}. No global install was attempted.')
    classes, dex = BUILD / 'android/classes', BUILD / 'android/dex'
    if classes.exists(): shutil.rmtree(classes)
    classes.mkdir(parents=True); dex.mkdir(parents=True, exist_ok=True)
    sources = sorted((ROOT / 'android/src').rglob('*.java'))
    run(Path(java) / 'bin/javac', '-source', '8', '-target', '8', '-Xlint:-options',
        '-cp', android, '-d', classes, *sources)
    run(tools / 'd8', '--min-api', '33', '--lib', android, '--output', dex, *sorted(classes.rglob('*.class')))
    helper = BUILD / 'input-share-helper.jar'
    with zipfile.ZipFile(helper, 'w', zipfile.ZIP_DEFLATED) as z:
        z.write(dex / 'classes.dex', 'classes.dex')
    print(f'Built helper: {helper}', flush=True)
    if opt.android_only: return
    configuration = 'release' if opt.release else 'debug'
    common = ['--package-path', ROOT / 'mac', '--scratch-path', BUILD / 'swift', '-c', configuration]
    run('/usr/bin/swift', 'build', *common)
    # Command Line Tools ships Swift but may omit XCTest. These core checks need neither Xcode nor dependencies.
    if opt.test: run('/usr/bin/swift', 'run', *common, '--skip-build', 'InputShareCoreChecks')
    binary_dir = Path(subprocess.check_output(['/usr/bin/swift', 'build', *map(str, common), '--show-bin-path'], text=True).strip())
    app = BUILD / 'MacTab Input Share.app'
    macos, resources = app / 'Contents/MacOS', app / 'Contents/Resources'
    macos.mkdir(parents=True, exist_ok=True); resources.mkdir(parents=True, exist_ok=True)
    shutil.copy2(binary_dir / 'MacTabInputShare', macos / 'MacTabInputShare')
    shutil.copy2(helper, resources / helper.name)
    shutil.copy2(ROOT / 'third-party/scrcpy-LICENSE', resources / 'scrcpy-LICENSE')
    shutil.copy2(ROOT / 'third-party/NOTICE.md', resources / 'NOTICE.md')
    with (app / 'Contents/Info.plist').open('wb') as f:
        plistlib.dump({
            'CFBundleName': 'MacTab Input Share', 'CFBundleDisplayName': 'MacTab 입력 공유',
            'CFBundleIdentifier': 'com.androidmac.mactab.inputshare',
            'CFBundleExecutable': 'MacTabInputShare', 'CFBundlePackageType': 'APPL',
            'CFBundleVersion': '2', 'CFBundleShortVersionString': '0.1.1',
            'LSMinimumSystemVersion': '14.0', 'LSUIElement': True,
            'NSHighResolutionCapable': True,
            'CFBundleURLTypes': [{
                'CFBundleURLName': 'com.androidmac.mactab.inputshare',
                'CFBundleURLSchemes': ['mactab-inputshare'],
            }],
            'NSBonjourServices': ['_mactab-input._tcp', '_mactab-tab-input._tcp', '_adb-tls-connect._tcp', '_adb-tls-pairing._tcp'],
            'NSLocalNetworkUsageDescription': '승인한 Galaxy Tab 또는 Windows PC에 키보드와 마우스 입력을 전달합니다.'
        }, f)
    identity = os.environ.get('MACTAB_SIGN', 'MacTab Local')
    known = subprocess.run(['/usr/bin/security', 'find-certificate', '-c', identity], capture_output=True).returncode == 0
    run('/usr/bin/codesign', '--force', '--sign', identity if known else '-', app)
    print(f'Built independent app: {app}', flush=True)


def build_desktop(opt):
    configuration = 'release' if opt.release else 'debug'
    scratch = BUILD / 'desktop-swift'
    common = ['--package-path', ROOT / 'mac', '--scratch-path', scratch, '-c', configuration,
              '-Xswiftc', '-DDESKTOP_INPUT_SHARE']
    run('/usr/bin/swift', 'build', *common, '--product', 'MacTabInputShare')
    binary_dir = Path(subprocess.check_output(['/usr/bin/swift', 'build', *map(str, common), '--show-bin-path'], text=True).strip())
    if opt.test:
        run('/usr/bin/swift', 'run', *common, 'InputShareCoreChecks')
        run(binary_dir / 'MacTabInputShare', '--check-desktop')
        run(binary_dir / 'MacTabInputShare', '--check-exchange-clipboard')
    out = opt.output_dir or BUILD / 'desktop'
    app = out / 'Mac Windows Input Share.app'
    macos = app / 'Contents/MacOS'
    macos.mkdir(parents=True, exist_ok=True)
    shutil.copy2(binary_dir / 'MacTabInputShare', macos / 'MacTabInputShare')
    helper_dir = app / 'Contents/Helpers'
    helper_dir.mkdir(parents=True, exist_ok=True)
    helper_env = dict(os.environ, GOTOOLCHAIN='local', CGO_ENABLED='0', GOOS='darwin',
                      GOARCH='arm64' if platform.machine() == 'arm64' else 'amd64')
    subprocess.run(['go','build','-trimpath','-ldflags=-s -w','-o',str(helper_dir / 'mactab-exchange'),'.'],
                   cwd=ROOT / 'windows', env=helper_env, check=True)
    with (app / 'Contents/Info.plist').open('wb') as f:
        plistlib.dump({
            'CFBundleName': 'Mac Windows Input Share',
            'CFBundleDisplayName': 'Mac ↔ Windows 입력 공유',
            'CFBundleIdentifier': 'com.androidmac.mactab.desktop-inputshare',
            'CFBundleExecutable': 'MacTabInputShare', 'CFBundlePackageType': 'APPL',
            'CFBundleVersion': '3', 'CFBundleShortVersionString': '0.3.0',
            'LSMinimumSystemVersion': '14.0', 'LSUIElement': True,
            'NSHighResolutionCapable': True, 'NSBonjourServices': ['_mactab-input._tcp', '_adb-tls-connect._tcp'],
            'NSLocalNetworkUsageDescription': 'Windows PC와 연결하여 키보드와 마우스를 공유합니다.'
        }, f)
    identity = os.environ.get('MACTAB_SIGN', 'MacTab Local')
    known = subprocess.run(['/usr/bin/security', 'find-certificate', '-c', identity], capture_output=True).returncode == 0
    run('/usr/bin/codesign', '--force', '--sign', identity if known else '-', helper_dir / 'mactab-exchange')
    run('/usr/bin/codesign', '--force', '--sign', identity if known else '-', app)
    print(f'Built isolated desktop app: {app}', flush=True)


if __name__ == '__main__': main()
