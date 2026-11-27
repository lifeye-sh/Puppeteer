import jenkins.model.Jenkins
import jenkins.install.InstallState
import hudson.security.HudsonPrivateSecurityRealm
import hudson.security.FullControlOnceLoggedInAuthorizationStrategy
import hudson.security.csrf.DefaultCrumbIssuer
import hudson.model.FreeStyleProject
import hudson.model.ParametersDefinitionProperty
import hudson.model.StringParameterDefinition
import hudson.tasks.Shell
import hudson.tasks.ArtifactArchiver

def j=Jenkins.get()
def token=new File('/run/secrets/lab-token').text.trim()
def realm=new HudsonPrivateSecurityRealm(false)
realm.createAccount('pdr-lab',token)
j.setSecurityRealm(realm)
def strategy=new FullControlOnceLoggedInAuthorizationStrategy()
strategy.setAllowAnonymousRead(false)
j.setAuthorizationStrategy(strategy)
j.setCrumbIssuer(new DefaultCrumbIssuer(true))
j.setNumExecutors(1)
j.setSlaveAgentPort(-1)
def job=j.getItem('pdr-sample')
if(job==null) job=j.createProject(FreeStyleProject,'pdr-sample')
job.setDescription('ISOLATED PDR LAB: imports a fixed simulated GitHub commit; not a production pipeline.')
job.setConcurrentBuild(false)
job.removeProperty(ParametersDefinitionProperty)
job.addProperty(new ParametersDefinitionProperty(new StringParameterDefinition('NT_RELEASE_REQUEST','','Release request correlation')))
job.getBuildersList().clear()
job.getBuildersList().add(new Shell('''set +x
TOKEN=$(cat /run/secrets/lab-token)
curl --fail --silent --show-error --header "Authorization: Bearer $TOKEN" --output app.zip http://github:8080/repos/pdr/sample/zipball/1111111111111111111111111111111111111111
unset TOKEN
sha256sum app.zip
'''))
job.getPublishersList().clear()
job.getPublishersList().add(new ArtifactArchiver('app.zip'))
job.save()
def cancellable=j.getItem('pdr-cancellable')
if(cancellable==null) cancellable=j.createProject(FreeStyleProject,'pdr-cancellable')
cancellable.setDescription('ISOLATED PDR LAB: cancellable sleep only.')
cancellable.setConcurrentBuild(false)
cancellable.removeProperty(ParametersDefinitionProperty)
cancellable.addProperty(new ParametersDefinitionProperty(new StringParameterDefinition('NT_RELEASE_REQUEST','','Release request correlation')))
cancellable.getBuildersList().clear()
cancellable.getBuildersList().add(new Shell('set +x\nsleep 60\n'))
cancellable.save()
j.setInstallState(InstallState.RUNNING)
j.save()
