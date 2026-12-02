# Образ Docker без демона: формат «docker save» (manifest.json + config + слой).
import hashlib, io, json, sys, tarfile, time

binpath, out, tag = sys.argv[1:4]
now = int(time.time())

def add_file(t, name, data, mode):
    ti = tarfile.TarInfo(name); ti.size = len(data); ti.mode = mode; ti.mtime = now
    t.addfile(ti, io.BytesIO(data))

def add_dir(t, name, mode):
    ti = tarfile.TarInfo(name); ti.type = tarfile.DIRTYPE; ti.mode = mode; ti.mtime = now
    t.addfile(ti)

lb = io.BytesIO()
with tarfile.open(fileobj=lb, mode="w", format=tarfile.USTAR_FORMAT) as t:
    # корневые сертификаты и часовые пояса встроены в программу — ОС в образе не нужна
    for d, m in [("etc", 0o755), ("data", 0o700), ("tmp", 0o1777)]:
        add_dir(t, d, m)
    add_file(t, "etc/passwd", b"root:x:0:0:root:/:/vlessgw\n", 0o644)
    add_file(t, "vlessgw", open(binpath, "rb").read(), 0o755)
layer = lb.getvalue()
lsha = hashlib.sha256(layer).hexdigest()
cfg = {
    "architecture": "amd64", "os": "linux",
    "created": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(now)),
    "config": {
        "Entrypoint": ["/vlessgw"],
        "Env": ["GW_DATA=/data", "GW_PANEL=:8090", "TZ=Europe/Moscow"],
        "ExposedPorts": {"1080/tcp": {}, "8090/tcp": {}},
        "Volumes": {"/data": {}},
        "WorkingDir": "/",
        "Labels": {"org.opencontainers.image.title": "VLESS-шлюз", "org.opencontainers.image.version": tag.split(":")[1]},
    },
    "rootfs": {"type": "layers", "diff_ids": ["sha256:" + lsha]},
    "history": [{"created": time.strftime("%Y-%m-%dT%H:%M:%SZ", time.gmtime(now)), "created_by": "vlessgw " + tag}],
}
cb = json.dumps(cfg, ensure_ascii=False, separators=(",", ":")).encode()
csha = hashlib.sha256(cb).hexdigest()
manifest = [{"Config": csha + ".json", "RepoTags": [tag], "Layers": [lsha + "/layer.tar"]}]
repo = {tag.split(":")[0]: {tag.split(":")[1]: lsha}}
with tarfile.open(out, "w", format=tarfile.USTAR_FORMAT) as t:
    add_dir(t, lsha, 0o755)
    add_file(t, lsha + "/VERSION", b"1.0", 0o644)
    add_file(t, lsha + "/json", json.dumps({"id": lsha}).encode(), 0o644)
    add_file(t, lsha + "/layer.tar", layer, 0o644)
    add_file(t, csha + ".json", cb, 0o644)
    add_file(t, "manifest.json", json.dumps(manifest).encode(), 0o644)
    add_file(t, "repositories", json.dumps(repo).encode(), 0o644)
print(out, len(layer), "layer sha", lsha[:12], "config", csha[:12])
