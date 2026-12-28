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
    static int Main() {
        try { return Run(); }
        catch (Exception e) {
            Console.Error.WriteLine("Preview failed. " + e.Message);
            if (!Console.IsInputRedirected) Console.ReadLine();
            return 1;
        }
    }
    static int Run() {
        var root=Path.Combine(Environment.GetFolderPath(Environment.SpecialFolder.LocalApplicationData),"DRED-NexusForever-Preview-0.1.1");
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
            Console.WriteLine("5. Select Launch WildStar in DRED. Use only the local login.");
            Console.WriteLine("Stop the server before closing DRED. Keep the profile private.");
            using (Process app=Process.Start(start)) {
                while(!app.WaitForExit(30)) {
                    while(listener.Pending()) ThreadPool.QueueUserWorkItem(Serve,listener.AcceptTcpClient());
                }
                listener.Stop();
                return app.ExitCode;
            }
        }
    }
}
