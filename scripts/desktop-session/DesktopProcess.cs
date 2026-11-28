using System;
using System.ComponentModel;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.Runtime.InteropServices;
using System.Security.Principal;
using System.Text;
using Microsoft.Win32.SafeHandles;

namespace NextTerminal.DesktopSession
{
    public static class DesktopProcess
    {
        [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
        static extern SafeFileHandle CreateFileW(string path, uint access, uint sharing, IntPtr security, uint disposition, uint flags, IntPtr template);

        sealed class DirectoryPins : IDisposable
        {
            internal readonly List<SafeFileHandle> Handles = new List<SafeFileHandle>();
            public void Dispose() { foreach (var h in Handles) h.Dispose(); }
        }

        // Hold each ancestor without delete sharing while CreateProcess opens the
        // approved image by name. This prevents directory rename/reparse swaps.
        public static IDisposable PinImageDirectory(string executable)
        {
            var pins = new DirectoryPins();
            try
            {
                var parents = new Stack<DirectoryInfo>();
                for (var d = new System.IO.FileInfo(executable).Directory; d != null; d = d.Parent)
                    parents.Push(d);
                foreach (var d in parents)
                {
                    var h = CreateFileW(d.FullName, 0x80, 3, IntPtr.Zero, 3, 0x02200000, IntPtr.Zero);
                    pins.Handles.Add(h);
                    if (h.IsInvalid || !GetFileInformationByHandle(h, out var info))
                        throw new Win32Exception(Marshal.GetLastWin32Error());
                    if ((info.Attributes & 0x400) != 0)
                        throw new IOException("Linked executable directory.");
                }
                return pins;
            }
            catch { pins.Dispose(); throw; }
        }
        [DllImport("wtsapi32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
        static extern bool WTSQuerySessionInformationW(IntPtr server, int session, int info, out IntPtr buffer, out int bytes);
        [DllImport("wtsapi32.dll")]
        static extern void WTSFreeMemory(IntPtr buffer);
        [DllImport("kernel32.dll", SetLastError = true)]
        static extern SafeProcessHandle OpenProcess(uint access, bool inherit, int pid);
        [DllImport("advapi32.dll", SetLastError = true)]
        static extern bool OpenProcessToken(SafeProcessHandle process, uint access, out SafeAccessTokenHandle token);
        [DllImport("advapi32.dll", SetLastError = true)]
        static extern bool GetTokenInformation(SafeAccessTokenHandle token, int info, out int value, int size, out int used);
        [DllImport("advapi32.dll", EntryPoint = "GetTokenInformation", SetLastError = true)]
        static extern bool GetTokenBuffer(SafeAccessTokenHandle token, int info, IntPtr data, int size, out int used);
        [StructLayout(LayoutKind.Sequential)]
        struct FileInfo
        {
            public uint Attributes;
            public System.Runtime.InteropServices.ComTypes.FILETIME Created, Accessed, Written;
            public uint Volume, SizeHigh, SizeLow, Links, IndexHigh, IndexLow;
        }
        [DllImport("kernel32.dll", SetLastError = true)]
        static extern bool GetFileInformationByHandle(SafeFileHandle file, out FileInfo info);
        [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
        static extern bool QueryFullProcessImageNameW(SafeProcessHandle process, int flags, StringBuilder file, ref int size);
        [DllImport("kernel32.dll", SetLastError = true, CharSet = CharSet.Unicode)]
        static extern uint GetFinalPathNameByHandleW(SafeFileHandle file, StringBuilder path, uint size, uint flags);
        [DllImport("kernel32.dll", SetLastError = true)]
        static extern uint WaitForSingleObject(SafeProcessHandle process, uint milliseconds);

        static string SessionValue(int session, int info)
        {
            if (!WTSQuerySessionInformationW(IntPtr.Zero, session, info, out var data, out var size))
                throw new Win32Exception(Marshal.GetLastWin32Error());
            try
            {
                if (data == IntPtr.Zero || size < (info == 8 ? 4 : 2))
                    throw new InvalidOperationException("Windows returned incomplete desktop session information.");
                // WTSConnectState = 8, WTSActive = 0.
                return info == 8 ? Marshal.ReadInt32(data).ToString() : Marshal.PtrToStringUni(data);
            }
            finally { WTSFreeMemory(data); }
        }

        public static string CheckSession(int session, string sid)
        {
            if (!Environment.UserInteractive || session <= 0 || SessionValue(session, 8) != "0")
                throw new InvalidOperationException("Use an active interactive Windows desktop session.");
            var account = new NTAccount(SessionValue(session, 7), SessionValue(session, 5));
            var desktopSid = (SecurityIdentifier)account.Translate(typeof(SecurityIdentifier));
            using (var identity = WindowsIdentity.GetCurrent())
            {
                if (desktopSid.Value != sid || identity.User.Value != sid || identity.IsSystem)
                    throw new UnauthorizedAccessException("Use the signed-in desktop account.");
                // WindowsIdentity.Groups omits the special logon group. TokenLogonSid
                // returns a TOKEN_GROUPS with the SID for this specific logon.
                GetTokenBuffer(identity.AccessToken, 28, IntPtr.Zero, 0, out var size);
                if (size < 16 || size > 4096) throw new Win32Exception(Marshal.GetLastWin32Error());
                IntPtr data = Marshal.AllocHGlobal(size);
                try
                {
                    if (!GetTokenBuffer(identity.AccessToken, 28, data, size, out var used))
                        throw new Win32Exception(Marshal.GetLastWin32Error());
                    if (Marshal.ReadInt32(data) == 1)
                    {
                        var logonSid = new SecurityIdentifier(Marshal.ReadIntPtr(data, IntPtr.Size));
                        if (logonSid.IsWellKnown(WellKnownSidType.LogonIdsSid)) return logonSid.Value;
                    }
                }
                finally { Marshal.FreeHGlobal(data); }
            }
            throw new UnauthorizedAccessException("The interactive logon SID is unavailable.");
        }

        public static bool IsRunning(string executable, SafeFileHandle pinned, string sid, int session)
        {
            if (!GetFileInformationByHandle(pinned, out var approved))
                throw new Win32Exception(Marshal.GetLastWin32Error());
            // LocalAppData may be redirected by a packaged Windows desktop host.
            // Compare kernel paths to bind the actual approved name, including its directory.
            var approvedPath = new StringBuilder(32768);
            uint nameLength = GetFinalPathNameByHandleW(pinned, approvedPath, (uint)approvedPath.Capacity, 2 /* VOLUME_NAME_NT */);
            if (nameLength == 0) throw new Win32Exception(Marshal.GetLastWin32Error());
            if (nameLength >= approvedPath.Capacity)
                throw new InvalidOperationException("The approved image path could not be resolved.");
            string approvedName = approvedPath.ToString();
            var candidates = Process.GetProcessesByName(Path.GetFileNameWithoutExtension(executable));
            bool uncertain = false;
            try
            {
                foreach (var candidate in candidates)
                {
                    try
                    {
                        // Discard other sessions before querying an image path or opening a token.
                        if (candidate.SessionId != session || candidate.HasExited) continue;
                        const uint limitedQueryAndSynchronize = 0x1000 | 0x100000;
                        using (var handle = OpenProcess(limitedQueryAndSynchronize, false, candidate.Id))
                        {
                            if (handle.IsInvalid)
                            {
                                if (Marshal.GetLastWin32Error() != 87) uncertain = true;
                                continue;
                            }
                            if (!OpenProcessToken(handle, 0x0008 /* TOKEN_QUERY */, out var token))
                                throw new Win32Exception(Marshal.GetLastWin32Error());
                            using (token)
                            using (var identity = new WindowsIdentity(token.DangerousGetHandle()))
                            {
                                if (identity.User.Value != sid) continue;
                                if (!GetTokenInformation(token, 12 /* TokenSessionId */, out var tokenSession, 4, out var used))
                                    throw new Win32Exception(Marshal.GetLastWin32Error());
                                if (used != 4) throw new InvalidOperationException("Windows returned an incomplete session identifier.");
                                if (tokenSession != session) continue;
                            }
                            var path = new StringBuilder(32768);
                            int length = path.Capacity;
                            if (!QueryFullProcessImageNameW(handle, 1 /* PROCESS_NAME_NATIVE */, path, ref length))
                                throw new Win32Exception(Marshal.GetLastWin32Error());
                            if (!String.Equals(approvedName, path.ToString(), StringComparison.OrdinalIgnoreCase)) continue;
                            path.Clear();
                            length = path.Capacity;
                            if (!QueryFullProcessImageNameW(handle, 0, path, ref length))
                                throw new Win32Exception(Marshal.GetLastWin32Error());
                            using (var actual = File.OpenRead(path.ToString()))
                            {
                                if (!GetFileInformationByHandle(actual.SafeFileHandle, out var image))
                                    throw new Win32Exception(Marshal.GetLastWin32Error());
                                if (image.Volume != approved.Volume || image.IndexHigh != approved.IndexHigh ||
                                    image.IndexLow != approved.IndexLow)
                                {
                                    // A different file now occupies the same image path.
                                    // The running process cannot be identified from this sample.
                                    uncertain = true;
                                    continue;
                                }
                            }
                            uint wait = WaitForSingleObject(handle, 0);
                            if (wait == 258 /* WAIT_TIMEOUT */) return true;
                            if (wait != 0) uncertain = true;
                        }
                    }
                    catch (InvalidOperationException) { uncertain = true; }
                    catch (Win32Exception) { uncertain = true; }
                }
            }
            finally { foreach (var candidate in candidates) candidate.Dispose(); }
            if (uncertain)
                throw new InvalidOperationException("Windows could not verify a matching candidate. Retry the observation.");
            return false;
        }
    }
}
