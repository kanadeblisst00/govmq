"""Create the disposable payment lab described in README.md."""
import json
import os
import subprocess
import time
from pathlib import Path

PREFIX = "govmq-dns-return-1012"
LABEL = "govmq.dns-return=1012"
ROOT = Path(os.environ["VMQ_PAYMENT_LAB_ROOT"]).resolve()
IMAGE = os.environ["VMQ_PAYMENT_IMAGE"]
LAB = ROOT / "dns-return-lab-1012"


def run(*args):
    return subprocess.check_output(list(args), text=True).strip()


def wait_ready(*args):
    for _ in range(30):
        result = subprocess.run(list(args), stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
        if result.returncode == 0:
            return
        time.sleep(1)
    raise RuntimeError("isolated service did not become ready")


for image in (IMAGE, "postgres:16", "python:3.12-slim-bookworm"):
    run("docker", "image", "inspect", image)
for kind, name in [("network", PREFIX + "-net")] + [
    ("container", PREFIX + "-" + service) for service in ("db", "app", "merchant")
]:
    result = subprocess.run(["docker", kind, "inspect", name],
                            stdout=subprocess.DEVNULL, stderr=subprocess.DEVNULL)
    if result.returncode == 0:
        raise RuntimeError("resource already exists: " + name)

LAB.mkdir(parents=True, exist_ok=False)
(LAB / "data").mkdir()
os.chmod(LAB / "data", 0o777)  # Only disposable synthetic merchant records.
run("docker", "network", "create", "--internal", "--subnet", "8.254.252.0/29",
    "--label", LABEL, PREFIX + "-net")
run("docker", "run", "-d", "--pull=never", "--network", PREFIX + "-net",
    "--ip", "8.254.252.3", "--name", PREFIX + "-db", "--label", LABEL,
    "-e", "POSTGRES_PASSWORD=isolated-payment-db", "-e", "POSTGRES_DB=govmq_payment", "postgres:16")
wait_ready("docker", "exec", PREFIX + "-db", "pg_isready", "-U", "postgres")

app_env = {
    "DATABASE_HOSTNAME": PREFIX + "-db", "DATABASE_DATABASE": "govmq_payment",
    "DATABASE_USERNAME": "postgres", "DATABASE_PASSWORD": "isolated-payment-db",
    "DATABASE_SSLMODE": "disable", "ADMIN_USERNAME": "fixtureadmin",
    "ADMIN_PASSWORD": "PaymentFixture1011!",
}
run("docker", "run", "-d", "--pull=never", "--name", PREFIX + "-app", "--label", LABEL,
    "--network", PREFIX + "-net", "--ip", "8.254.252.4", "--read-only", "--cap-drop", "ALL",
    "--security-opt", "no-new-privileges", "--tmpfs", "/app/runtime:uid=1000,gid=1000,size=32m",
    "--tmpfs", "/tmp:uid=1000,gid=1000,size=32m",
    *(arg for key, value in app_env.items() for arg in ("-e", key + "=" + value)), IMAGE)
wait_ready("docker", "exec", PREFIX + "-app", "govmq", "healthcheck")

settings = {
    "pid": "1000", "key": "isolated-payment-fixture-key", "wxpay": "weixin://isolated-payment-fixture",
    "time_interval": "0", "pay_num": "0", "email": "", "e_state": "0",
}
# All values are fixed synthetic data, never production configuration.
sql = "UPDATE setting SET vvalue=CASE vkey " + " ".join(
    "WHEN '" + key + "' THEN '" + value + "'" for key, value in settings.items()
) + " ELSE vvalue END WHERE vkey IN (" + ",".join("'" + key + "'" for key in settings) + ");"
subprocess.run(["docker", "exec", "-i", PREFIX + "-db", "psql", "-U", "postgres",
                "-d", "govmq_payment", "-v", "ON_ERROR_STOP=1"], input=sql, text=True, check=True)

merchant_env = {
    "PAYMENT_PUBLIC_URL": "http://127.0.0.1:28151",
    "MERCHANT_RETURN_URL": "http://govmq-return-1012.127.0.0.1.nip.io",
    "MERCHANT_CALLBACK_URL": "http://8.254.252.2", "PAYMENT_CASE_PREFIX": "DNS-RETURN-1012",
}
run("docker", "run", "-d", "--pull=never", "--name", PREFIX + "-merchant", "--label", LABEL,
    "--network", PREFIX + "-net", "--ip", "8.254.252.2", "--read-only", "--cap-drop", "ALL",
    "--security-opt", "no-new-privileges", "--user", "1000:1000", "--tmpfs", "/tmp",
    "-v", str(Path(__file__).resolve().with_name("merchant.py")) + ":/fixture.py:ro",
    "-v", str(LAB / "data") + ":/data",
    *(arg for key, value in merchant_env.items() for arg in ("-e", key + "=" + value)),
    "python:3.12-slim-bookworm", "python", "/fixture.py")
network = json.loads(run("docker", "network", "inspect", PREFIX + "-net"))[0]
assert network["Internal"]
print(json.dumps(dict(network=network["Name"], internal=True, app="8.254.252.4:28019",
                      merchant="8.254.252.2:80", image=IMAGE, data=str(LAB / "data"))))
