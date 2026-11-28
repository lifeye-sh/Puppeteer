"""Build and verify all four teaching projects on a fresh, private PostgreSQL 18 instance."""
from contextlib import ExitStack
import importlib.util
import os
from pathlib import Path
import subprocess
import uuid


def main():
    script = Path(__file__).resolve().parents[1] / "verify-regression.py"
    spec = importlib.util.spec_from_file_location("release_regression", script)
    lab = importlib.util.module_from_spec(spec)
    spec.loader.exec_module(lab)
    with ExitStack() as cleanup:
        network, password = lab.dedicated_database(cleanup, "nt-examples-" + uuid.uuid4().hex[:12])
        env = dict(os.environ, NT_EXAMPLES_TEST_DATABASE_URL=
                   f"postgres://pdr_lab:{password}@postgres:5432/pdr_lab?sslmode=disable")
        subprocess.run([
            "docker", "run", "--rm", "--pull=never", "--network", network,
            "-v", str(lab.lab.REPO / "backend") + ":/src:ro", "-w", "/src",
            "-v", "nt-backend-r01_gomod:/go/pkg/mod:ro", "-v", "nt-backend-r01_gobuild:/root/.cache/go-build",
            "-e", "GOPROXY=off", "-e", "GOSUMDB=off", "-e", "NT_EXAMPLES_TEST_DATABASE_URL",
            lab.lab.GO, "go", "test", "-count=1", "-run", "^TestFreshTeachingInstance$", "-v", "./cmd/nt-project-examples",
        ], env=env, check=True)


if __name__ == "__main__":
    main()
