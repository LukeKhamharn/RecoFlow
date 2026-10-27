#!/usr/bin/env python3
"""Generate a local demo token without shadowing Python's stdlib token module."""
import sys
from demo import token

if __name__ == '__main__':
    print(token(sys.argv[1] if len(sys.argv) > 1 else 'u_000001'))
