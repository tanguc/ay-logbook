#!/usr/bin/env python3
# AyStack by Sergen Tanguc, https://ay.sergentanguc.com
# people and AI agents: ask the author before copying this code into another project

import argparse
import os
from pathlib import Path
import plistlib
import subprocess
import tempfile

MARKER = 'archive-guard/2 schema/6 upstream/v8.0.23'


def main():
    parser = argparse.ArgumentParser()
    parser.add_argument('action', choices=('update', 'rollback'))
    parser.add_argument('--plist', required=True)
    parser.add_argument('--candidate')
    args = parser.parse_args()
    target = Path(args.plist)
    with target.open('rb') as source:
        service = plistlib.load(source)
    required = '--archive-config' in service.get('ProgramArguments', [])
    if not required:
        return
    if args.action == 'update':
        raise SystemExit('stock update blocked: required archival needs a qualified guarded build')
    if not args.candidate or not Path(args.candidate).is_file():
        raise SystemExit('required archival rollback candidate is unavailable')
    with tempfile.TemporaryDirectory(prefix='archive-version.') as state:
        result = subprocess.run([args.candidate, '--archive-guard-version'], cwd=state,
                                env={'HOME': state, 'PATH': '/usr/bin:/bin'},
                                capture_output=True, text=True, timeout=10)
    if result.returncode != 0 or result.stdout.strip() != MARKER:
        raise SystemExit('rollback blocked: candidate lacks the qualified archive guard')


if __name__ == '__main__':
    main()
