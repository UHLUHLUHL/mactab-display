#!/usr/bin/env python3
"""Opt-in native-input smoke check on an already authorized, unlocked Galaxy Tab.

No APK installation, ADB server restart, persistent setting, click, or text input.
Moves the cursor, briefly holds Shift, checks release/leases, then restores its position.
"""
import argparse
import json
import os
from pathlib import Path
import secrets
import select
import socket
import statistics
import subprocess
import time
import uuid

ROOT = Path(__file__).resolve().parents[1]
ADB = os.environ.get('ADB', str(Path.home() / 'Library/Android/sdk/platform-tools/adb'))


class Session:
    def __init__(self, serial):
        self.serial = serial
        self.name = 'mactab-inputshare-' + str(uuid.uuid4())
        self.remote = '/data/local/tmp/' + self.name + '.jar'
        self.token = secrets.token_hex(32)
        self.process = self.connection = None
        self.port = None
        self.buffer = b''
        self.epoch = self.seq = 0

    def adb(self, *args):
        return subprocess.check_output([ADB, '-s', self.serial, *args], text=True, timeout=15)

    def __enter__(self):
        try:
            self.adb('push', str(ROOT / '.build/input-share-helper.jar'), self.remote)
            self.process = subprocess.Popen([ADB, '-s', self.serial, 'shell',
                'CLASSPATH=' + self.remote, 'app_process', '/', 'com.mactab.inputshare.Main', self.name, self.token],
                stdout=subprocess.PIPE, stderr=subprocess.STDOUT)
            ready, _, _ = select.select([self.process.stdout], [], [], 15)
            if not ready or self.process.stdout.readline().strip() != b'READY':
                raise RuntimeError('Helper did not become ready')
            self.port = int(self.adb('forward', 'tcp:0', 'localabstract:' + self.name).strip())
            self.connection = socket.create_connection(('127.0.0.1', self.port), timeout=3)
            self.connection.setsockopt(socket.IPPROTO_TCP, socket.TCP_NODELAY, 1)
            self.send(type='hello', protocol=1, token=self.token)
            self.hello = self.wait('hello')
            return self
        except BaseException:
            self.__exit__(None, None, None)
            raise

    def __exit__(self, *_):
        if self.connection:
            try: self.send(type='stop')
            except OSError: pass
            self.connection.close()
        if self.process:
            try: self.process.communicate(timeout=6)
            except subprocess.TimeoutExpired:
                self.process.terminate()
                self.process.communicate(timeout=3)
        if self.port:
            try: self.adb('forward', '--remove', 'tcp:' + str(self.port))
            except subprocess.SubprocessError: pass
        try: self.adb('shell', 'rm', '-f', self.remote)
        except subprocess.SubprocessError: pass

    def send(self, **message):
        self.connection.sendall(json.dumps(message, separators=(',', ':')).encode() + b'\n')

    def wait(self, kind, predicate=lambda m: True, timeout=3):
        end = time.monotonic() + timeout
        while time.monotonic() < end:
            while b'\n' not in self.buffer:
                self.connection.settimeout(max(0.001, end - time.monotonic()))
                data = self.connection.recv(32768)
                if not data: raise RuntimeError('Helper disconnected')
                self.buffer += data
            line, self.buffer = self.buffer.split(b'\n', 1)
            message = json.loads(line)
            if message['type'] == kind and predicate(message): return message
            if message['type'] == 'rejected' and kind == 'entered':
                raise RuntimeError('Entry rejected: ' + message['reason'])
        raise TimeoutError(kind)

    def enter(self, x, y):
        self.epoch += 1; self.seq = 0
        self.send(type='enter', epoch=self.epoch, x=x, y=y)
        return self.wait('entered', lambda m: m['epoch'] == self.epoch)

    def input(self, **message):
        self.seq += 1
        self.send(epoch=self.epoch, seq=self.seq, ack=True, **message)
        return self.wait('ack', lambda m: m['seq'] == self.seq)

    def leave(self):
        self.send(type='leave', epoch=self.epoch)
        return self.wait('left', lambda m: m['epoch'] == self.epoch)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument('--serial', required=True, help='Exact serial from adb devices -l')
    args = parser.parse_args()
    with Session(args.serial) as s:
        h = s.hello
        if h['locked']: raise SystemExit('Unlock the Galaxy Tab before this input check.')
        w, height = h['width'], h['height']
        print('Native backend:', h['backend'], 'display:', w, height, flush=True)
        try:
            entries = []
            for name, x, y in [('left', 3, height / 2), ('right', w - 4, height / 2),
                               ('top', w / 2, 3), ('bottom', w / 2, height - 4)]:
                start = time.perf_counter(); state = s.enter(x, y)
                elapsed = (time.perf_counter() - start) * 1000
                assert abs(state['x'] - x) <= 3 and abs(state['y'] - y) <= 3, state
                entries.append(round(elapsed, 2))
                print('Entry', name, 'ms:', round(elapsed, 2), flush=True)
                s.leave()
            s.enter(w / 2, height / 2)
            s.input(type='pointer', dx=12, dy=8, buttons=0)
            moved = s.wait('state', lambda m: m['lastSeq'] == s.seq and (abs(m['x'] - w / 2) > 4 or abs(m['y'] - height / 2) > 4))
            s.input(type='keyboard', report=[2, 0, 0, 0, 0, 0, 0, 0])
            s.input(type='keyboard', report=[0] * 8)
            s.input(type='scroll', x=0, y=0)
            s.send(type='pointer', epoch=s.epoch, seq=s.seq, dx=0, dy=0, buttons=0, ack=True)
            s.wait('ignored', lambda m: m['seq'] == s.seq)
            s.send(type='pointer', epoch=s.epoch - 1, seq=s.seq + 1, dx=0, dy=0, buttons=0, ack=True)
            s.wait('ignored')
            rtts, submissions = [], []
            for _ in range(30):
                start = time.perf_counter(); ack = s.input(type='pointer', dx=0, dy=0, buttons=0)
                rtts.append((time.perf_counter() - start) * 1000)
                submissions.append((ack['submittedNs'] - ack['receivedNs']) / 1e6)
            # Deliberately stop heartbeats while a modifier is down; Android must release it.
            s.input(type='keyboard', report=[2, 0, 0, 0, 0, 0, 0, 0])
            revoked = s.wait('revoked', timeout=2)
            assert revoked['reason'] == 'lease_expired' and not revoked['active'], revoked
            s.send(type='pointer', epoch=s.epoch, seq=s.seq + 1, dx=0, dy=0, buttons=0, ack=True)
            s.wait('ignored')
            print('PASS: four entry edges, real cursor motion, HID keyboard/scroll, stale sequence/epoch, 350 ms release lease')
            print(json.dumps({'input_ack_round_trip_ms': {'p50': round(statistics.median(rtts), 2), 'p95': round(sorted(rtts)[28], 2)},
                              'android_submission_ms_p50': round(statistics.median(submissions), 3),
                              'entry_round_trip_ms': entries,
                              'note': 'Not one-way or physical-to-visible latency; ADB wireless transport included.'}, ensure_ascii=False))
        finally:
            try: s.enter(h['x'], h['y']); s.leave()
            except Exception as error: print('Cursor restore:', error)


if __name__ == '__main__': main()
