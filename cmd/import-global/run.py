"""Run beside the Linux binary and manifest on the AWS Docker host."""
import json
import os
import subprocess
import sys

def inspect(container, template):
    return subprocess.check_output(["docker", "inspect", "--format", template, container], text=True).strip()

source = dict(item.split("=", 1) for item in json.loads(inspect("musicapp-api", "{{json .Config.Env}}")))
env = {key: source[key] for key in ("DATABASE_URL", "R2_ENDPOINT", "R2_REGION", "R2_ACCESS_KEY", "R2_SECRET_KEY", "R2_ORIGINALS_BUCKET")}
ip = inspect("musicapp-mysql", "{{range .NetworkSettings.Networks}}{{.IPAddress}}{{end}}")
assert ip and "tcp(mysql:3306)" in env["DATABASE_URL"]
env["DATABASE_URL"] = env["DATABASE_URL"].replace("tcp(mysql:3306)", f"tcp({ip}:3306)")
os.execve("./import-global", ["./import-global", *sys.argv[1:]], env)
