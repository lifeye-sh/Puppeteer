using System;
using System.IO;
using System.Reflection;
using System.Security.Cryptography;
using System.Windows.Forms;
using Microsoft.Win32;

[assembly: AssemblyTitle("Next Terminal desktop session pilot")]
[assembly: AssemblyVersion("1.0.0.0")]
[assembly: AssemblyFileVersion("1.0.0.0")]

internal static class Pilot
{
    const string Name = "Next Terminal desktop session pilot";
    const string Publisher = "Next Terminal test fixtures";
    const string Version = "1.0.0";
    const string RegistryPath = @"Software\Microsoft\Windows\CurrentVersion\Uninstall\NtPdr18DesktopPilot";
    static readonly string Folder = Path.Combine(
        Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData), "NtPdr18DesktopPilot");
    static readonly string Installed = Path.Combine(Folder, "NtDesktopPilot.exe");
    static readonly string Source = Assembly.GetExecutingAssembly().Location;

    static string Digest(string file)
    {
        using (var hash = SHA256.Create())
        using (var stream = File.OpenRead(file))
            return BitConverter.ToString(hash.ComputeHash(stream));
    }

    static void RejectLink(string path)
    {
        if ((File.GetAttributes(path) & FileAttributes.ReparsePoint) != 0)
            throw new IOException("The pilot path contains a link: " + path);
    }

    static bool OwnsInstallation()
    {
        using (var key = Registry.CurrentUser.OpenSubKey(RegistryPath))
        {
            if (key == null && !Directory.Exists(Folder)) return false;
            if (key == null || !File.Exists(Installed)) throw new IOException("The pilot directory or registration already exists. Review its contents.");
            RejectLink(Folder);
            RejectLink(Installed);
            if (!String.Equals(key.GetValue("InstallLocation") as string, Folder, StringComparison.OrdinalIgnoreCase) ||
                (string)key.GetValue("Publisher") != Publisher || (string)key.GetValue("DisplayVersion") != Version ||
                Digest(Installed) != Digest(Source))
                throw new IOException("The pilot files or registration differ from this build.");
            return true;
        }
    }

    static void Install()
    {
        if (OwnsInstallation()) throw new IOException("The pilot is already installed.");
        Directory.CreateDirectory(Folder);
        RejectLink(Folder);
        File.Copy(Source, Installed, false);
        try
        {
            using (var key = Registry.CurrentUser.CreateSubKey(RegistryPath))
            {
                key.SetValue("DisplayName", Name);
                key.SetValue("Publisher", Publisher);
                key.SetValue("DisplayVersion", Version);
                key.SetValue("InstallLocation", Folder);
            }
        }
        catch
        {
            File.Delete(Installed);
            if (Directory.GetFileSystemEntries(Folder).Length == 0) Directory.Delete(Folder);
            throw;
        }
    }

    static void Remove()
    {
        if (!OwnsInstallation()) throw new IOException("The pilot is not installed.");
        File.Delete(Installed);
        Registry.CurrentUser.DeleteSubKey(RegistryPath);
        if (Directory.GetFileSystemEntries(Folder).Length == 0) Directory.Delete(Folder);
    }

    [STAThread]
    static void Main()
    {
        Application.EnableVisualStyles();
        Application.SetCompatibleTextRenderingDefault(false);
        if (!Environment.UserInteractive) return;
        var installedCopy = String.Equals(Source, Installed, StringComparison.OrdinalIgnoreCase);
        using (var window = new Form { Text = installedCopy ? Name : Name + " - Setup", Width = 540,
            Height = 240, StartPosition = FormStartPosition.CenterScreen, MaximizeBox = false })
        using (var description = new Label { Dock = DockStyle.Fill, Padding = new Padding(16), AutoSize = false })
        using (var actions = new FlowLayoutPanel { Dock = DockStyle.Bottom, Height = 54, Padding = new Padding(8) })
        using (var close = new Button { Text = "Close", AutoSize = true })
        using (var action = new Button { AutoSize = true })
        {
            close.Click += delegate { window.Close(); };
            if (installedCopy)
            {
                description.Text = "Desktop application 1.0.0 is running in this user session. Close this window to stop it.";
            }
            else
            {
                bool present = false;
                try
                {
                    present = OwnsInstallation();
                    description.Text = present ? "Remove this pilot from the current user profile. Close the installed application first."
                        : "Install the pilot into the current user profile at " + Installed + ". Setup registers version 1.0.0 for this user.";
                }
                catch (Exception e) { description.Text = e.Message; action.Enabled = false; }
                action.Text = present ? "Remove pilot" : "Install pilot";
                action.Click += delegate
                {
                    try
                    {
                        if (present) Remove(); else Install();
                        description.Text = present ? "Removal complete." : "Installation complete. Open " + Installed + " when ready to observe it.";
                        action.Enabled = false;
                    }
                    catch (Exception e) { description.Text = "Operation failed: " + e.Message; }
                };
                actions.Controls.Add(action);
            }
            actions.Controls.Add(close);
            window.Controls.Add(description);
            window.Controls.Add(actions);
            Application.Run(window);
        }
    }
}
