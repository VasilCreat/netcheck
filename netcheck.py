#!/usr/bin/env python3
"""NetCheck — мониторинг сети для офиса: каналы между серверами, устройства, принтеры, сервисы, почта.

Запуск:  python3 netcheck.py [--port 8088] [--data DIR] [--token SECRET]
Нужно:   Python 3.9+, ping (iputils), iperf3. Внешних Python-зависимостей нет.
"""
import os
import sys

sys.path.insert(0, os.path.dirname(os.path.abspath(__file__)))

from nc.app import main  # noqa: E402

if __name__ == "__main__":
    main()
