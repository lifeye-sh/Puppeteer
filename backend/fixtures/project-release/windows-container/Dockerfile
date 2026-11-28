# escape=`
ARG BASE_IMAGE
FROM ${BASE_IMAGE}
HEALTHCHECK --interval=3s --timeout=2s --start-period=5s CMD ["cmd.exe", "/D", "/C", "if exist C:\\fixture-ready (exit /b 0) else (exit /b 1)"]
CMD ["powershell.exe", "-NoProfile", "-NonInteractive", "-Command", "[IO.File]::WriteAllText('C:\\fixture-ready','ready'); while ($true) { Start-Sleep -Seconds 60 }"]
