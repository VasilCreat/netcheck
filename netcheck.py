#!/usr/bin/env python3
"""Точка входа NetCheck."""
import sys
import os
sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))
from nc.app import main
if __name__ == "__main__":
    main()
