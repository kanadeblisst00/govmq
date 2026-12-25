"""Remove only this disposable lab; retain synthetic evidence on the host."""
import json
import subprocess


def run(*args):
    return subprocess.check_output(list(args), text=True).strip()


names = ["govmq-dns-return-1012-" + service for service in ("app", "merchant", "db")]
for name in names:
    container = json.loads(run("docker", "inspect", name))[0]
    if container["Config"]["Labels"].get("govmq.dns-return") != "1012":
        raise RuntimeError("refusing to remove a container outside this test lab: " + name)
network = json.loads(run("docker", "network", "inspect", "govmq-dns-return-1012-net"))[0]
if network["Labels"].get("govmq.dns-return") != "1012" or not network["Internal"]:
    raise RuntimeError("refusing to remove a network outside this internal test lab")
for name in names:
    run("docker", "rm", "-fv", name)
run("docker", "network", "rm", "govmq-dns-return-1012-net")
print(json.dumps(dict(owned_resources_removed=True, database_anonymous_volume_removed=True,
                      synthetic_evidence_retained=True)))
