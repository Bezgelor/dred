// Small Windows bootstrap for the single, signed DRED helper. Only unpack
// Python before answering status. The worker extracts the game services.
using System;
using System.IO;
using System.IO.Compression;
using System.Diagnostics;
using System.Reflection;
using System.Runtime.InteropServices;

static class Launcher
{
    [DllImport("kernel32.dll", SetLastError=true)]
    static extern IntPtr CreateJobObject(IntPtr attributes, string name);
    [DllImport("kernel32.dll", SetLastError=true)]
    static extern bool AssignProcessToJobObject(IntPtr job, IntPtr process);
    [DllImport("kernel32.dll", SetLastError=true)]
    static extern bool SetInformationJobObject(IntPtr job, int kind, byte[] data, int size);

    static void OwnChildren()
    {
        // JobObjectExtendedLimitInformation on x64, JOB_OBJECT_LIMIT_KILL_ON_JOB_CLOSE.
        // Only the launcher owns the non-inheritable handle. Keep it open until exit.
        IntPtr job = CreateJobObject(IntPtr.Zero, null);
        byte[] limits = new byte[144];
        BitConverter.GetBytes(0x2000).CopyTo(limits, 16);
        if (job == IntPtr.Zero || !SetInformationJobObject(job, 9, limits, limits.Length)
            || !AssignProcessToJobObject(job, Process.GetCurrentProcess().Handle))
            throw new InvalidOperationException("Cannot supervise server processes.");
    }

    static int Main(string[] args)
    {
        if (args.Length != 1 || args[0] != "--control-stdio") return 1;
        OwnChildren();
        string exe = Assembly.GetExecutingAssembly().Location;
        string dir = Path.Combine(Path.GetTempPath(), "nf-" + Guid.NewGuid().ToString("N"));
        Directory.CreateDirectory(dir);
        try {
            using (var zip = ZipFile.OpenRead(exe)) {
                foreach (var file in zip.Entries) {
                    if (!file.FullName.StartsWith("bootstrap/", StringComparison.Ordinal)) continue;
                    if (file.FullName != "bootstrap/" + file.Name) throw new InvalidDataException();
                    file.ExtractToFile(Path.Combine(dir, file.Name));
                }
            }
            var info = new ProcessStartInfo(Path.Combine(dir, "python.exe"),
                "-I -B -X utf8 server.py --control-stdio");
            info.WorkingDirectory = dir;
            info.UseShellExecute = false;
            info.CreateNoWindow = true;
            info.RedirectStandardInput = true;
            info.RedirectStandardOutput = true;
            info.EnvironmentVariables["DRED_NEXUS_EXE"] = exe;
            using (var p = Process.Start(info)) {
                // CREATE_NO_WINDOW gives the child no console. Forward both
                // pipes explicitly and preserve EOF even during a long setup.
                var input = new System.Threading.Thread(delegate() {
                    try {
                        using (var dest = p.StandardInput.BaseStream)
                            Console.OpenStandardInput().CopyTo(dest);
                    } catch (IOException) {
                        // The worker closed its pipe during shutdown.
                    }
                });
                input.IsBackground = true;
                input.Start();
                p.StandardOutput.BaseStream.CopyTo(Console.OpenStandardOutput());
                p.WaitForExit();
                return p.ExitCode;
            }
        } finally {
            Directory.Delete(dir, true);
        }
    }
}
