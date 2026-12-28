// Tiny desktop stand-in for the private preview packaging check on Windows.
using System;
using System.IO;
using System.Net;
using System.Web.Script.Serialization;

static class TestPreview {
    static int Main() {
        var json = new JavaScriptSerializer();
        string host = json.Deserialize<dynamic>(File.ReadAllText("profile/state.json"))["server"];
        var feed = Environment.GetEnvironmentVariable("DRED_DEV_NEXUS_FEED") + "/windows-x86_64/";
        if (!host.StartsWith("http://127.0.0.1:") || !feed.StartsWith(host+"/")) return 2;
        if (Directory.Exists("profile/plugins") || Directory.Exists("profile/nexus-forever")) return 3;
        using (var c = new WebClient { Proxy=null }) {
            string path = host + "/api/v1/projects";
            if (!c.DownloadString(path+"?kind=plugin").Contains("NexusForever Server")) return 4;
            dynamic project=json.DeserializeObject(c.DownloadString(path+"/nexus-forever"));
            string beta=project["latest"]["beta"];
            dynamic release=json.DeserializeObject(c.DownloadString(path+"/nexus-forever/releases/"+beta));
            if ((string)release["version"] != beta) return 9;
            if (c.DownloadData((string)release["file"]["url"]).Length!=(int)release["file"]["size"]) return 5;
            dynamic manifest=json.DeserializeObject(c.DownloadString(feed+"manifest.json"));
            if (c.DownloadData(feed+"manifest.sig").Length!=64) return 6;
            if (c.DownloadData(feed+(string)manifest["helper_sha256"]).Length!=(int)manifest["helper_size"]) return 7;
            try { c.DownloadData(host + "/profile/state.json"); return 8; }
            catch(WebException e) { if (((HttpWebResponse)e.Response).StatusCode != HttpStatusCode.NotFound) throw; }
            Console.WriteLine("PASS private catalogue, plugin, manifest, helper and profile isolation");
        }
        return 0;
    }
}
