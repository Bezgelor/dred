// Private test only. Serve the two signed packages to an isolated copy of DRED.
// Only explicit catalogue paths can be read. The user profile is never served.
using System;
using System.Collections.Generic;
using System.Diagnostics;
using System.IO;
using System.IO.Compression;
using System.Net;
using System.Net.Sockets;
using System.Reflection;
using System.Runtime.InteropServices;
using System.Text;
using System.Threading;
using System.Web.Script.Serialization;

static class PrivatePreview {
    static readonly JavaScriptSerializer Json = new JavaScriptSerializer();
    static readonly string Self = Assembly.GetExecutingAssembly().Location;
    static string Profile, Base;
    static Dictionary<string,string> Routes;

    static string Read(ZipArchive z, string name) {
        using (var reader = new StreamReader(z.GetEntry(name).Open())) return reader.ReadToEnd();
    }
    static void Serve(object obj) {
        using (var client = (TcpClient)obj) {
            try {
                client.ReceiveTimeout = 3000;
                client.SendTimeout = 30000;
                var stream = client.GetStream();
                var line = new StringBuilder();
                for (int i=0; i<16384; ++i) {
                    int b = stream.ReadByte();
                    if (b == -1) return;
                    line.Append((char)b);
                    if (b == 10 && line.Length >= 4 && line.ToString(line.Length-4,4) == "\r\n\r\n") break;
                }
                string[] args = line.ToString().Split('\r')[0].Split(' ');
                string entry;
                if (args.Length != 3 || args[0] != "GET" || !Routes.TryGetValue(args[1].Split('?')[0], out entry)) {
                    Write(stream, "HTTP/1.1 404 Not Found\r\nContent-Length: 0\r\nConnection: close\r\n\r\n");
                    return;
                }
                using (var z = ZipFile.OpenRead(Self)) {
                    bool json = entry.StartsWith("api/");
                    var file = z.GetEntry(entry);
                    var bytes = json ? Encoding.UTF8.GetBytes(Read(z, entry).Replace("PREVIEW_ORIGIN",Base)) : null;
                    Write(stream, "HTTP/1.1 200 OK\r\nContent-Type: " + (json ? "application/json" : "application/octet-stream")
                        + "\r\nContent-Length: " + (json ? bytes.Length : file.Length) + "\r\nConnection: close\r\n\r\n");
                    if (json) stream.Write(bytes,0,bytes.Length);
                    else using (var input = file.Open()) input.CopyTo(stream);
                }
            } catch (IOException) { } catch (SocketException) { }
        }
    }
    static void Write(Stream s, string message) {
        byte[] data=Encoding.ASCII.GetBytes(message);
        s.Write(data,0,data.Length);
    }
    // WildStar expects /auth as the first word, without an executable name.
    [StructLayout(LayoutKind.Sequential)]
    struct Startup {
        public int size;
        public IntPtr reserved,desktop,title;
        public int x,y,width,height,xchars,ychars,fill,flags;
        public short show,bytes;
        public IntPtr extra,input,output,error;
    }
    struct Info { public IntPtr process,thread; public int pid,tid; }
    [DllImport("kernel32.dll",CharSet=CharSet.Unicode,SetLastError=true)]
    static extern bool CreateProcess(string app, StringBuilder args, IntPtr pa, IntPtr ta, bool inherit,
        uint flags, IntPtr env, string directory, ref Startup start, out Info info);
    [DllImport("kernel32.dll")] static extern bool CloseHandle(IntPtr handle);
    static void LaunchGame() {
        var settings=Json.Deserialize<Dictionary<string,object>>(File.ReadAllText(Path.Combine(Profile,"state.json")));
        object folder;
        if (!settings.TryGetValue("client_dir",out folder) || !(folder is string)) {
            Console.WriteLine("Choose Client64 in DRED Settings first."); return;
        }
        var exe=Path.Combine((string)folder,"WildStar64.exe");
        if (!File.Exists(exe)) { Console.WriteLine("Check the game folder in Settings."); return; }
        if (!File.Exists(Path.Combine(Profile,"nexus-forever","personal","Account.txt")) ||
            !Array.Exists(System.Net.NetworkInformation.IPGlobalProperties.GetIPGlobalProperties().GetActiveTcpListeners(),
                ep => ep.Port == 24000 && ep.Address.Equals(IPAddress.Loopback))) {
            Console.WriteLine("Wait for NexusForever to say Running first."); return;
        }
        var si=new Startup(); si.size=Marshal.SizeOf(si);
        Info pi;
        var args=new StringBuilder("/auth 127.0.0.1 /authNc 127.0.0.1 /lang en /patcher 127.0.0.1 /SettingsKey WildStar /realmDataCenterId 9");
        if (!CreateProcess(exe,args,IntPtr.Zero,IntPtr.Zero,false,0,IntPtr.Zero,(string)folder,ref si,out pi)) {
            Console.WriteLine("Windows could not launch WildStar. Error " + Marshal.GetLastWin32Error()); return;
        }
        CloseHandle(pi.thread); CloseHandle(pi.process);
    }
    static int Main() {
        try { return Run(); }
        catch (Exception e) {
            Console.Error.WriteLine("Preview failed. " + e.Message);
            if (!Console.IsInputRedirected) Console.ReadLine();
            return 1;
        }
    }
    static int Run() {
        var root=Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),"DRED-NexusForever-Preview");
        Directory.CreateDirectory(root);
        using (var guard = File.Open(Path.Combine(root,"preview.lock"),FileMode.OpenOrCreate,FileAccess.ReadWrite,FileShare.None)) {
            Profile=Path.Combine(root,"profile");
            string settings=Path.Combine(Profile,"state.json");
            string addons=Path.Combine(Profile,"Addons");
            Directory.CreateDirectory(addons);
            var config=File.Exists(settings) ? Json.Deserialize<Dictionary<string,object>>(File.ReadAllText(settings))
                : new Dictionary<string,object>{{"addons_dir",addons}};
            var listener=new TcpListener(IPAddress.Loopback,0);
            listener.Start();
            Base="http://127.0.0.1:" + ((IPEndPoint)listener.LocalEndpoint).Port;
            config["server"]=Base;
            string temp=settings+".new";
            File.WriteAllText(temp,Json.Serialize(config));
            if (File.Exists(settings)) File.Replace(temp,settings,null); else File.Move(temp,settings);
            string exe=Path.Combine(root,"DRED Preview.exe");
            var start=new ProcessStartInfo(exe){WorkingDirectory=root,UseShellExecute=false};
            using (var z=ZipFile.OpenRead(Self)) {
                Routes=Json.Deserialize<Dictionary<string,string>>(Read(z,"routes.json"));
                start.EnvironmentVariables["DRED_APP_DEV_KEY"]=Read(z,"plugin.pub");
                start.EnvironmentVariables["DRED_DEV_NEXUS_PUBLIC_KEY"]=Read(z,"runtime.pub");
                start.EnvironmentVariables["DRED_DEV_NEXUS_FEED"]=Base+"/nexus";
                z.GetEntry("desktop").ExtractToFile(exe,true);
                foreach (var entry in z.Entries) {
                    if (entry.FullName.StartsWith("Notices/")) {
                        Directory.CreateDirectory(Path.Combine(root,"Notices"));
                        entry.ExtractToFile(Path.Combine(root,"Notices",entry.Name),true);
                    }
                }
            }
            Console.WriteLine("DRED private preview   |   Keep this window open while testing.");
            Console.WriteLine("1. Settings > Game folder > Client64. Leave the Addons folder alone.");
            Console.WriteLine("2. Browse > NexusForever Server > Install. Review its permissions.");
            Console.WriteLine("3. Get NexusForever > Install helper > Check status > Set up world.");
            Console.WriteLine("4. Start server. When Running, select Show local login file.");
            Console.WriteLine("5. Press L in this window to launch WildStar. Use only the local login.");
            Console.WriteLine("Stop the server before closing DRED. Keep the profile private.");
            using (Process app=Process.Start(start)) {
                while(!app.WaitForExit(30)) {
                    while(listener.Pending()) ThreadPool.QueueUserWorkItem(Serve,listener.AcceptTcpClient());
                    if (!Console.IsInputRedirected && Console.KeyAvailable && Console.ReadKey(true).Key==ConsoleKey.L)
                        try { LaunchGame(); } catch (Exception e) { Console.WriteLine(e.Message); }
                }
                listener.Stop();
                return app.ExitCode;
            }
        }
    }
}
