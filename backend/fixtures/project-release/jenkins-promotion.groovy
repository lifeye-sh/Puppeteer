import hudson.model.FreeStyleProject
import hudson.security.FullControlOnceLoggedInAuthorizationStrategy
import hudson.security.HudsonPrivateSecurityRealm
import hudson.tasks.ArtifactArchiver
import hudson.tasks.Shell
import jenkins.install.InstallState
import jenkins.model.Jenkins

def server = Jenkins.get()
def realm = new HudsonPrivateSecurityRealm(false)
realm.createAccount('fixture-local', UUID.randomUUID().toString())
server.setSecurityRealm(realm)
def strategy = new FullControlOnceLoggedInAuthorizationStrategy()
strategy.setAllowAnonymousRead(false)
server.setAuthorizationStrategy(strategy)
server.setSlaveAgentPort(-1)
server.setNumExecutors(1)
server.setInstallState(InstallState.RUNNING)

def job = server.createProject(FreeStyleProject, 'pdr12-verified-promotion')
job.setConcurrentBuild(false)
job.getBuildersList().add(new Shell('''#!/bin/sh
set -eu
export PYTHONHOME=/opt/ci-python
export LD_LIBRARY_PATH=/opt/ci-python/lib
exec /opt/ci-python/bin/python3 -B /fixtures/jenkins-promotion.py
'''))
job.getPublishersList().add(new ArtifactArchiver('promotion-receipt.json'))
job.save()
server.save()
if (job.scheduleBuild2(0) == null) throw new IllegalStateException('Unable to queue the PDR-12 fixture build')
