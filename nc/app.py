"""Запуск NetCheck."""
import argparse
import os
import platform
import shutil
import signal
import socket
import sys
from http.server import ThreadingHTTPServer

from . import bot, checks, core, devices, mail, notify, printers, speed, update, users, web


class Server(ThreadingHTTPServer):
    daemon_threads = True
    allow_reuse_address = True


def main():
    env = os.environ.get
    ap = argparse.ArgumentParser(description="NetCheck — мониторинг сети, устройств, принтеров, сервисов и почты")
    ap.add_argument("--bind", default=env("NETCHECK_BIND", "0.0.0.0"))
    ap.add_argument("--port", type=int, default=int(env("NETCHECK_PORT", 8088)))
    ap.add_argument("--token", default=env("NETCHECK_TOKEN", ""),
                    help="токен для первой настройки (создания администратора)")
    ap.add_argument("--data", default=env("NETCHECK_DATA", "/data" if os.path.isdir("/data")
                                          else os.path.join(core.APP_DIR, "netcheck-data")),
                    help="папка для настроек и истории")
    ap.add_argument("--iperf-port", type=int, default=int(env("NETCHECK_IPERF_PORT", 5201)))
    ap.add_argument("--no-iperf-server", action="store_true",
                    default=env("NETCHECK_NO_IPERF_SERVER", "") not in ("", "0", "false"))
    args = ap.parse_args()

    core.DATA_DIR = args.data
    os.makedirs(core.DATA_DIR, exist_ok=True)
    web.TOKEN["v"] = args.token
    speed.IPERF["port"] = args.iperf_port

    # корректная остановка: процесс № 1 в контейнере без обработчика не слышит SIGTERM
    def stop(signum, frame):
        try:
            speed.stop_iperf()
            users.save_sessions(True)
            checks.save()
            printers.save_state()
            mail.save_state()
        finally:
            os._exit(0)
    signal.signal(signal.SIGTERM, stop)
    signal.signal(signal.SIGINT, stop)

    core.load_config()
    core.load_events()
    users.load()
    users.ensure_bootstrap()
    core.INFO.update(hostname=socket.gethostname(), ip=core.primary_ip(), port=args.port,
                     os=f"{platform.system()} {platform.release()}", iperf3=speed.iperf_version(),
                     ping=shutil.which("ping") is not None)
    if not core.INFO["iperf3"]:
        core.log("Внимание: iperf3 не найден — тесты скорости работать не будут")

    notify.start()
    speed.start(args.no_iperf_server)
    devices.load()
    core.start_thread(devices.loop, name="devices")
    printers.load()
    core.start_thread(printers.loop, name="printers")
    checks.start()
    mail.start()
    bot.start()
    update.start()

    srv = Server((args.bind, args.port), web.Handler)
    setup = "" if users.has_admin() else " — откройте страницу и создайте администратора"
    print(f"NetCheck {core.VERSION} запущен: http://{core.INFO['ip']}:{args.port}/{setup} "
          f"(данные: {os.path.abspath(core.DATA_DIR)})", flush=True)
    try:
        srv.serve_forever()
    except KeyboardInterrupt:
        pass


if __name__ == "__main__":
    sys.exit(main())
