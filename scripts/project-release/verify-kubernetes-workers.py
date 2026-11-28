"""Exercise a release plan on two disposable kind clusters with dedicated workers."""
import argparse
import base64
from contextlib import ExitStack
from datetime import datetime, timezone
import gzip
import hashlib
import io
import ipaddress
import json
import os
from pathlib import Path
import re
import subprocess
import sys
import tarfile
import tempfile
import time
import uuid
from urllib.parse import urlsplit
from urllib.request import build_opener, ProxyHandler, Request

ROOT = Path(__file__).resolve().parents[2]
OUTPUT = ROOT / ".local/pdr/phase3/kubernetes-workers"
NODE = "kindest/node:v1.34.0@sha256:7416a61b42b1662ca6ca89f02028ac133a309a2a30ba309614e8ec94d976dc5a"
REGISTRY = "public.ecr.aws/docker/library/registry@sha256:a3d8aaa63ed8681a604f1dea0aa03f100d5895b6a58ace528858a7b332415373"
GO = "public.ecr.aws/docker/library/golang:1.27.3-alpine@sha256:fa3d596898d9f126af7c01d14ee7597bab3f39cccf392ef36b69fe77cd681f18"
NS = "nt-acceptance"
REPO = "nt-images.invalid/team/web"


def run(*args, data=None, env=None, timeout=300):
    result = subprocess.run(list(map(str, args)), input=data, capture_output=True,
                            text=True, encoding="utf-8", errors="replace", env=env, timeout=timeout)
    if result.returncode:
        # Credentials are only captured through successful dedicated kubectl reads.
        raise RuntimeError(f"{args[0]} {args[1]}: {result.stderr[-2500:]}")
    return result.stdout.strip()


def write_json(path, value):
    temp = path.with_suffix(".tmp")
    temp.write_text(json.dumps(value, indent=2) + "\n", encoding="utf-8")
    temp.replace(path)


def at():
    return datetime.now(timezone.utc).isoformat()


def checked_subnet(value):
    subnet = ipaddress.ip_network(value)
    if subnet.version != 4 or not subnet.subnet_of(ipaddress.ip_network("10.0.0.0/8")) or not 24 <= subnet.prefixlen <= 27:
        raise ValueError("choose a dedicated 10.x subnet between /24 and /27")
    ids = run("docker","network","ls","-q").splitlines()
    ranges = [cfg["Subnet"] for net in json.loads(run("docker","network","inspect",*ids))
              for cfg in net.get("IPAM",{}).get("Config") or [] if cfg.get("Subnet")]
    if sys.platform == "win32":
        ranges += run("powershell.exe","-NoProfile","-Command",
                      "Get-NetRoute -AddressFamily IPv4 | Select-Object -ExpandProperty DestinationPrefix -Unique").splitlines()
    elif sys.platform.startswith("linux"):
        ranges += [r["dst"] for r in json.loads(run("ip","-j","-4","route","show","table","all"))
                   if r.get("dst") and r["dst"] != "default"]
    else:
        raise RuntimeError("host route verification currently supports Windows and Linux")
    for entry in ranges:
        route = ipaddress.ip_network(entry, strict=False)
        if route.version == 4 and route.prefixlen and subnet.overlaps(route):
            raise RuntimeError(f"proposed subnet {subnet} overlaps {route}; use --subnet")
    return str(subnet)


def publish_images(args, context, port):
    """Push two minimal Linux OCI images to the disposable loopback registry."""
    context.mkdir()
    (context/"serve.go").write_text('''package main
import ("log"; "net/http")
func main() { log.Fatal(http.ListenAndServe(":8080", http.FileServer(http.Dir("/srv")))) }
''', encoding="utf-8")
    cmd = ["docker","run","--rm","--pull=never","--network","none","--cpus","2",
           "-v",str(context)+":/fixture","-w","/fixture","-e","CGO_ENABLED=0",
           "-e","GOMAXPROCS=2","-e","GO111MODULE=off"]
    if args.go_cache:
        cmd += ["-v",args.go_cache+":/root/.cache/go-build"]
    run(*cmd,args.go_image,"go","build","-trimpath","-ldflags=-s -w","-o","serve","serve.go")
    local = "http://127.0.0.1:"+port
    repo = "/v2/team/web"
    opener = build_opener(ProxyHandler({}))
    def request(method,path,body=None,media="application/octet-stream"):
        with opener.open(Request(local+path,data=body,method=method,
                                 headers={"Content-Type":media}),timeout=60) as response:
            return response.headers
    def digest(data):
        return "sha256:"+hashlib.sha256(data).hexdigest()
    def upload(data,media):
        start = urlsplit(request("POST",repo+"/blobs/uploads/",b"")["Location"])
        query = start.query+"&" if start.query else ""
        ref = digest(data)
        request("PUT",start.path+"?"+query+"digest="+ref,data)
        return {"digest":ref,"size":len(data),"mediaType":media}
    def layer(name,data,mode):
        buf = io.BytesIO()
        with tarfile.open(mode="w",fileobj=buf) as tar:
            entry = tarfile.TarInfo(name)
            entry.size,entry.mode = len(data),mode
            tar.addfile(entry,io.BytesIO(data))
        raw = buf.getvalue()
        return digest(raw), upload(gzip.compress(raw,mtime=0),"application/vnd.oci.image.layer.v1.tar+gzip")
    def encode(obj):
        return json.dumps(obj,separators=(",",":")).encode()
    exe,exeblob = layer("serve",(context/"serve").read_bytes(),0o755)
    images = {}
    for key,version in [("Old","v1"),("New","v2")]:
        content,blob = layer("srv/version",(version+"\n").encode(),0o444)
        cfg = upload(encode({"architecture":"amd64","os":"linux","config":{"User":"65534","Entrypoint":["/serve"]},
                             "rootfs":{"type":"layers","diff_ids":[exe,content]}}),"application/vnd.oci.image.config.v1+json")
        media = "application/vnd.oci.image.manifest.v1+json"
        manifest = encode({"schemaVersion":2,"mediaType":media,"config":cfg,"layers":[exeblob,blob]})
        got = request("PUT",repo+"/manifests/"+version,manifest,media)["Docker-Content-Digest"]
        if got != digest(manifest):
            raise RuntimeError("registry returned an unexpected manifest digest")
        images[key] = REPO+"@"+got
    return images


def snapshot(kubectl, phase, image, version):
    kubectl("rollout", "status", "deployment/web", "--timeout=150s")
    deployment = json.loads(kubectl("get", "deployment", "web", "-o", "json"))
    pods = json.loads(kubectl("get", "pods", "-l", "app=web", "-o", "json"))["items"]
    pods = [p for p in pods if not p["metadata"].get("deletionTimestamp")
            and p["spec"]["containers"][0]["image"] == image]
    if len(pods) != 1:
        raise RuntimeError(f"{phase}: expected one current Pod for {image}")
    pod = pods[0]
    pod_name, pod_uid = pod["metadata"]["name"], pod["metadata"]["uid"]
    status = pod["status"]["containerStatuses"][0]
    if not status["ready"] or not pod["spec"]["nodeName"].endswith("-worker"):
        raise RuntimeError(f"{phase}: Pod is not ready on the designated worker")
    events = json.loads(kubectl("get", "events", "--field-selector",
                                f"involvedObject.uid={pod_uid}", "-o", "json"))["items"]
    pulled = [e["message"] for e in events if e["reason"] == "Pulled"
              and "Successfully pulled image" in e["message"] and image in e["message"]]
    if not pulled:
        raise RuntimeError(f"{phase}: missing worker pull event")
    body = kubectl("get", "--raw", f"/api/v1/namespaces/{NS}/pods/{pod_name}:8080/proxy/version")
    if body != version:
        raise RuntimeError(f"{phase}: unexpected HTTP body {body!r}")
    return {"at": at(), "deploymentUID": deployment["metadata"]["uid"],
            "generation": deployment["metadata"]["generation"],
            "revision": deployment["metadata"]["annotations"]["deployment.kubernetes.io/revision"],
            "podUID": pod_uid, "pod": pod_name, "worker": pod["spec"]["nodeName"],
            "image": image, "imageID": status["imageID"], "ready": True,
            "pullEvent": pulled[0], "httpBody": body}


def compile_acceptance(args, target):
    print("Building release candidate test before starting clusters",flush=True)
    target.mkdir()
    filenames = ("project_kubernetes_test.go","project_kubernetes_worker_test.go")
    overlay = {"/src/internal/application/"+f:"/fixtures/"+f for f in filenames}
    write_json(target/"overlay.json", {"Replace":overlay})
    cmd = ["docker","run","--rm","--pull=never","--network","none","--cpus","3","--memory","3g",
           "-v",str(args.source/"backend")+":/src:ro","-v",str(target)+":/out",
           "-v",str(ROOT/"backend/internal/application")+":/fixtures:ro",
           "-v",args.go_modules+":/go/pkg/mod:ro","-w","/src","-e","GOMAXPROCS=3",
           "-e","GOPROXY=off","-e","GOSUMDB=off"]
    if args.go_cache:
        cmd += ["-v",args.go_cache+":/root/.cache/go-build"]
    run(*cmd,args.go_image,"go","test","-vet=off","-overlay=/out/overlay.json","-c","-p","2",
        "-o","/out/release.test","./internal/application",timeout=1200)


def start_fixture(stack, network, group, name, image, *options):
    cid = run("docker", "create", "--pull=never", "--name", name, "--network", network,
              "--label", "nt.acceptance=" + group, *options, image)
    stack.callback(run, "docker", "rm", "-f", "-v", cid)
    run("docker", "start", cid)
    return cid


def exercise(args, report, out, shared, stack):
    suffix = uuid.uuid4().hex[:9]
    group = "nt-pdr-workers-" + suffix
    report["runId"] = group
    network = group + "-net"
    print("Starting isolated run", group, flush=True)
    for volume in [args.go_modules, args.go_cache]:
        if volume:
            run("docker","volume","inspect","--format","{{.Name}}",volume)
    artifact = shared.parent/"binary"
    compile_acceptance(args,artifact)
    subnet = checked_subnet(args.subnet)
    report["networkSubnet"] = subnet
    net_id = run("docker", "network", "create", "--subnet", subnet, "--label", "nt.acceptance=" + group, network)
    stack.callback(run, "docker", "network", "rm", net_id)
    env = {**os.environ, "KIND_EXPERIMENTAL_DOCKER_NETWORK": network,
           "KIND_EXPERIMENTAL_PROVIDER": "docker", "KUBECONFIG": str(shared.parent/"unused-kubeconfig")}
    registry = group + "-registry"
    start_fixture(stack, network, group, registry, args.registry_image, "-p", "127.0.0.1::5000")
    port = run("docker", "port", registry, "5000/tcp").split(":")[-1]
    if not port.isdigit():
        raise RuntimeError("unexpected registry port")
    images = publish_images(args, shared.parent/"image", port)
    write_json(shared/"images.json", images)
    report["images"] = images
    start_fixture(stack, network, group, group+"-db", args.postgres_image, "-e", "POSTGRES_HOST_AUTH_METHOD=trust")
    config = shared.parent/"kind.yaml"
    config.write_text("""kind: Cluster
apiVersion: kind.x-k8s.io/v1alpha4
containerdConfigPatches:
  - |-
    [plugins."io.containerd.grpc.v1.cri".registry]
      config_path = "/etc/containerd/certs.d"
networking:
  apiServerAddress: "127.0.0.1"
nodes:
  - role: control-plane
  - role: worker
""", encoding="utf-8")
    clients, servers = {}, {}
    for name in ["east","west"]:
        cluster = group+"-"+name
        cfg = shared.parent/(name+".kubeconfig")
        # A private kubeconfig is passed to create and delete. Never load a user's contexts.
        stack.callback(run, args.kind, "delete", "cluster", "--name", cluster, "--kubeconfig", cfg, env=env)
        print("Bootstrapping", cluster, flush=True)
        run(args.kind, "create", "cluster", "--name", cluster, "--config", config,
            "--kubeconfig", cfg, "--image", NODE, "--wait", "150s", env=env, timeout=360)
        def kube(*terms, data=None, cfg=cfg):
            return run(args.kubectl,"--kubeconfig",cfg,"--namespace",NS,*terms,data=data,timeout=180)
        clients[name] = kube
        nodes = run(args.kind,"get","nodes","--name",cluster,env=env).splitlines()
        if set(nodes) != {cluster+"-control-plane",cluster+"-worker"}:
            raise RuntimeError("unexpected kind nodes")
        certdir = "/etc/containerd/certs.d/nt-images.invalid"
        hosts = f'[host."http://{registry}:5000"]\n  capabilities = ["pull","resolve"]\n'
        for node in nodes:
            run("docker","exec",node,"mkdir","-p",certdir)
            run("docker","exec","-i",node,"cp","/dev/stdin",certdir+"/hosts.toml",data=hosts)
        kube("create","namespace",NS)
        kube("create","serviceaccount","release")
        verbs = "get,patch" if name=="east" else "get"
        kube("create","role","release","--verb="+verbs,"--resource=deployments.apps","--resource-name=web")
        kube("create","rolebinding","release","--role=release","--serviceaccount="+NS+":release")
        labels = {"app":"web"}
        container = {"name":"app","image":images["Old"],"imagePullPolicy":"Always",
                     "readinessProbe":{"httpGet":{"path":"/version","port":8080},"periodSeconds":1}}
        deployment = {"apiVersion":"apps/v1","kind":"Deployment","metadata":{"name":"web"},
                      "spec":{"replicas":1,"selector":{"matchLabels":labels},"template":{"metadata":{"labels":labels},
                      "spec":{"nodeSelector":{"kubernetes.io/hostname":cluster+"-worker"},
                              "automountServiceAccountToken":False,"containers":[container]}}}}
        kube("create","-f","-",data=json.dumps(deployment))
        internal = run(args.kind,"get","kubeconfig","--internal","--name",cluster,env=env)
        # Extract only endpoint and public CA. Keep admin certificates outside the release runner.
        server = re.search(r"^\s*server:\s*(https://\S+)\s*$",internal,re.M).group(1)
        ca = kube("config","view","--minify","--raw","-o","jsonpath={.clusters[0].cluster.certificate-authority-data}")
        (shared/(name+".crt")).write_bytes(base64.b64decode(ca,validate=True))
        (shared/(name+".token")).write_text(kube("create","token","release","--duration=30m"),encoding="utf-8")
        servers[name] = server
        report["baseline"][name] = snapshot(kube,name+" baseline",images["Old"],"v1")
        print(name, "worker served baseline v1", flush=True)

    runner = group+"-release"
    cmd = ["docker","create","--pull=never","--name",runner,"--network",network,
           "--label","nt.acceptance="+group,"--cpus","3","--memory","3g",
           "-v",str(args.source/"backend")+":/src:ro","-v",str(shared)+":/accept",
           "-v",str(artifact)+":/bin-test:ro","-w","/src/internal/application",
           "-e","GOMAXPROCS=3","-e","NT_TEST_KUBERNETES_WORKERS=/accept",
           "-e",f"NT_TEST_DATABASE_URL=postgres://postgres@{group}-db/postgres?sslmode=disable"]
    cmd += [args.go_image,"/bin-test/release.test","-test.timeout=15m","-test.v",
            "-test.run=^TestProjectKubernetes(MultiClusterRelease|WorkerRelease)$"]
    runner_id = run(*cmd)
    stack.callback(run,"docker","rm","-fv",runner_id)
    log = stack.enter_context((out/"release.log").open("w",encoding="utf-8"))
    proc = subprocess.Popen(["docker","start","-a",runner_id],stdout=log,stderr=subprocess.STDOUT)
    def stop_runner():
        if proc.poll() is None:
            run("docker","stop","--time","2",runner_id)
            proc.wait(timeout=30)
    stack.callback(stop_runner)
    def wait(file, timeout=300):
        deadline = time.monotonic()+timeout
        while not (shared/file).exists():
            if proc.poll() is not None or time.monotonic()>deadline:
                raise RuntimeError("Release verifier stopped at "+file+"; see release.log")
            time.sleep(.3)
        return json.loads((shared/file).read_text(encoding="utf-8"))

    # A cold Go build can take several minutes before the API test starts.
    request = wait("targets.json",timeout=900)
    report["planPath"] = request["planPath"]
    clusters = []
    for target in request["targets"]:
        name = target["cluster"]
        kube = clients[name]
        kube("label","deployment","web","release.next-terminal.io/project="+request["projectId"],
             "release.next-terminal.io/unit="+request["unitId"])
        grant = {k:target[k] for k in ["assetId","namespace","deployment","container"]}
        grant.update(projectId=request["projectId"],unitId=request["unitId"],
                     uid=report["baseline"][name]["deploymentUID"],repository=REPO)
        clusters.append({"name":name,"server":servers[name],"caFile":"/accept/"+name+".crt",
                         "tokenFile":"/accept/"+name+".token","grants":[grant]})
    write_json(shared/"clusters.json",{"clusters":clusters})
    report["partialFailure"] = wait("west-denied.json")
    east = snapshot(clients["east"], "east deployed",images["New"],"v2")
    west = snapshot(clients["west"], "west denied",images["Old"],"v1")
    report["afterFailure"] = {"east":east, "west":west}
    if west["podUID"] != report["baseline"]["west"]["podUID"]:
        raise RuntimeError("denied target replaced its Pod")
    clients["west"]("patch","role","release","--type=json","-p",json.dumps([
        {"op":"add","path":"/rules/0/verbs/-","value":"patch"}]))
    write_json(shared/"retry-west.ok",True)
    report["retried"] = wait("both-ready.json")
    stable = snapshot(clients["east"],"east untouched",images["New"],"v2")
    if any(stable[k]!=east[k] for k in ["deploymentUID","generation","revision","podUID"]):
        raise RuntimeError("retrying west unexpectedly changed east")
    report["afterRetry"] = {"east":stable,"west":snapshot(clients["west"],"west retried",images["New"],"v2")}
    write_json(shared/"rollback.ok",True)
    report["rollbacks"] = wait("restored.json")
    report["restored"] = {n:snapshot(k,n+" restored",images["Old"],"v1") for n,k in clients.items()}
    if proc.wait(timeout=30) or run("docker","inspect","--format","{{.State.ExitCode}}",runner_id)!="0":
        raise RuntimeError("release integration test did not finish successfully")
    print("Both workers returned v1 after rollback",flush=True)


def main():
    parser = argparse.ArgumentParser(description=__doc__)
    parser.add_argument("--kind",default="kind")
    parser.add_argument("--kubectl",default="kubectl")
    parser.add_argument("--go-image",default=GO)
    parser.add_argument("--go-modules",default="nt-backend-r01_gomod")
    parser.add_argument("--go-cache",default="",help="Optional Go build cache volume")
    parser.add_argument("--registry-image",default=REGISTRY)
    parser.add_argument("--postgres-image",default="postgres:18-alpine")
    parser.add_argument("--subnet",default="10.253.241.0/26",help="Dedicated non-overlapping Docker network")
    parser.add_argument("--source",type=Path,default=ROOT,help="Candidate repository to verify")
    args = parser.parse_args()
    args.source = args.source.resolve()
    if not (args.source/"backend/go.mod").is_file():
        parser.error("--source must point to a Next Terminal repository")
    OUTPUT.mkdir(parents=True,exist_ok=True)
    out = OUTPUT/(datetime.now(timezone.utc).strftime("%Y%m%d-%H%M%S")+"-"+uuid.uuid4().hex[:5])
    out.mkdir()
    report = {"startedAt":at(),"sourceCommit":run("git","-C",args.source,"rev-parse","HEAD"),
              "node":NODE,"baseline":{},"status":"running"}
    try:
        with tempfile.TemporaryDirectory(prefix="secrets-",dir=out) as tmp, ExitStack() as stack:
            shared = Path(tmp)/"shared"
            shared.mkdir()
            exercise(args,report,out,shared,stack)
        group = report["runId"]
        leftovers = []
        for key in ["nt.acceptance="+group, "io.x-k8s.kind.cluster="+group+"-east",
                    "io.x-k8s.kind.cluster="+group+"-west"]:
            leftovers += run("docker","ps","-aq","--filter","label="+key).splitlines()
        leftovers += run("docker","network","ls","-q","--filter","label=nt.acceptance="+group).splitlines()
        if leftovers:
            raise RuntimeError("some run-owned resources remain after cleanup")
        report["cleanup"] = {"containers":0,"networks":0,"credentialsRemoved":not Path(tmp).exists()}
        report["status"]="passed"
    except (OSError,RuntimeError,subprocess.SubprocessError,ValueError) as exc:
        report.update(status="failed",error=str(exc))
    finally:
        report["finishedAt"]=at()
        write_json(out/"verification.json",report)
        print(out/"verification.json",report["status"],report.get("error",""),flush=True)
    return 0 if report["status"]=="passed" else 1


if __name__=="__main__":
    raise SystemExit(main())
