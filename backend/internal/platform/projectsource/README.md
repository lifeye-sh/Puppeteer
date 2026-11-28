# Fixed source artifacts

This package reads already completed GitHub Actions or Jenkins builds. It never
executes repository code or submits a build. Application authorization,
credential resolution, source configuration and persistence are caller duties.

GitHub selections pin repository, workflow run ID, artifact ID, complete commit
SHA and ZIP SHA-256. Both run and artifact metadata must agree; failed, expired
or fork-origin artifacts are rejected. Artifact size and digest are checked
before and after download. The archive itself is validated by artifactzip.
See the official [artifact API](https://docs.github.com/en/rest/actions/artifacts)
and [workflow run API](https://docs.github.com/en/rest/actions/workflow-runs).

Jenkins selections pin folder/job, numeric completed build, archived ZIP path and
expected SHA-256. The build must report SUCCESS and exactly one matching archived
artifact. The expected hash is provided from the build's trusted output, not
invented from bytes after retrieval. See the official
[Remote Access API](https://www.jenkins.io/doc/book/using/remote-access-api/).

Requests use bounded deadlines, headers, metadata and archive sizes. DNS answers
are checked and connections dial their checked IPs, without environment proxies.
Private endpoints require an explicit trusted caller policy; HTTP is restricted
to private/loopback endpoints. Link-local, unspecified and multicast addresses
are always denied. Jenkins redirects are refused. A GitHub archive may use one
HTTPS download redirect; the download client carries no GitHub credentials and
permits only public destinations. URLs, response bodies and credentials do not
appear in returned errors.

GitHub public cloud is the only GitHub endpoint exposed by the application.
The package's private fixture constructor is used only by in-package tests.
GitHub Enterprise, arbitrary job names outside the portable path grammar,
build submission, log streaming, webhooks and build cancellation are not yet
implemented.
