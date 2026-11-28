# escape=`
ARG BASE_IMAGE
FROM ${BASE_IMAGE}
ARG FIXTURE_VERSION=v1
ENV NT_FIXTURE_VERSION=${FIXTURE_VERSION}
COPY http-app.ps1 C:/http-app.ps1
EXPOSE 8080
HEALTHCHECK --interval=3s --timeout=8s --start-period=5s CMD ["powershell.exe", "-NoProfile", "-NonInteractive", "-File", "C:\\http-app.ps1", "-Check"]
CMD ["powershell.exe", "-NoProfile", "-NonInteractive", "-File", "C:\\http-app.ps1"]
