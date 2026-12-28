"""Apply the preview changes to a fresh copy of a5befcbc, under Source/."""
import os
from pathlib import Path


def edit(path, old, new):
    file = Path("NexusForever." + path)
    data = file.read_text()
    if data.count(old) != 1:
        raise SystemExit(f"Unexpected NexusForever source in {file}")
    file.write_text(data.replace(old, new))


# The container is already disposing its services by the time GridEntity.Dispose
# runs. Retain the manager at collection creation and unload exactly once.
entity = "Game/Entity/GridEntity.cs"
edit(entity, "protected IScriptCollection scriptCollection;", """private IScriptManager collectionOwner;
        protected IScriptCollection scriptCollection
        {
            get;
            set
            {
                collectionOwner = ScriptManager.Instance;
                field = value;
            }
        }""")
edit(entity, """if (scriptCollection != null)
                ScriptManager.Instance.Unload(scriptCollection);""",
     """var owner = Interlocked.Exchange(ref collectionOwner, null);
            if (owner != null && scriptCollection != null)
                owner.Unload(scriptCollection);""")

# Avoid racing the first character projection against login and logout.
edit("Network.Internal/ServiceCollectionExtensions.cs", "o.Decorate<IPipeline>", """o.SetNumberOfWorkers(1);
                    o.SetMaxParallelism(1);
                    o.Decorate<IPipeline>""")

# WildStar 16042 rejects movement control removal and quest deltas before
# ServerChangeWorld. Keep the normal releases on subsequent teleports.
edit("Game/Entity/Player.cs", """            SetControl(null);

            // the platform""", """            // A character entering the world does not control a unit until after ServerChangeWorld.
            if (ControlGuid.HasValue)
                SetControl(null);

            // the platform""")
edit("Game/Quest/Quest.cs", """            player.Session.EnqueueMessageEncrypted(new ServerQuestStateChange
            {
                QuestId    = Id,
                QuestState = State
            });""", """            // On initial load ServerQuestInit supplies the current state after world entry.
            if (player.Map != null)
                player.Session.EnqueueMessageEncrypted(new ServerQuestStateChange
                {
                    QuestId    = Id,
                    QuestState = State
                });""")

# Filter movement per recipient so players already in the world keep seeing it.
visible = """                if (!includeSelf && (Guid == entity.Guid || ControllerGuid == entity.Guid))
                    continue;

"""
send = "                player.Session.EnqueueMessageEncrypted(message);"
edit("Game/Entity/WorldEntity.cs", visible + send, visible + """                // OnEnteredWorld synchronises movement once the client can accept it.
                if (player.IsLoading && message is NexusForever.Network.World.Message.Model.ServerEntityCommand)
                    continue;

""" + send)

# The upstream WebSocket console can issue admin commands without a login.
edit("WorldServer/WorldServer.cs", """.ConfigureWebHostDefaults(wb =>
                {
                    WorldServerEmbeddedWebServer.Build(wb);
                })
                .UseWindowsService()""", ".UseWindowsService()")

# Nexus.Archive otherwise brings in SharpCompress 0.22.0 transitively.
edit("MapGenerator/NexusForever.MapGenerator.csproj", '<PackageReference Include="Nexus.Archive" />',
     '<PackageReference Include="Nexus.Archive" />\n    <PackageReference Include="SharpCompress" VersionOverride="0.48.0" />')
source = Path(__file__).with_name("ClientArchive.cs")
Path("NexusForever.MapGenerator/ClientArchive.cs").write_bytes(source.read_bytes())
for path, archive, entry in (
    ("ExtractionManager", "archive", "fileEntry"),
    ("GenerationManager", "ArchiveManager.Instance.MainArchive", "grid"),
    ("GameTable/GameTableManager", "ArchiveManager.Instance.MainArchive", "file"),
):
    edit("MapGenerator/" + path + ".cs", f"{archive}.OpenFileStream({entry})",
         f"ClientArchive.Open({archive}, {entry})")
edit("MapGenerator/ExtractionManager.cs", "string filePath = Path.Combine(outputDir, fileEntry.FileName);",
     """if (Path.GetFileName(fileEntry.FileName) != fileEntry.FileName ||
                fileEntry.FileName.Contains('\\\\') || fileEntry.FileName is "" or "." or "..")
                throw new InvalidDataException("Expected a single filename.");
            string filePath = Path.Combine(outputDir, fileEntry.FileName);""")

# DRED runs without a Windows console. Ask each host to drain and save
# through its normal lifetime callbacks, without opening another listener.
if os.name == "nt":
    for project, entry in (
        ("WorldServer", "WorldServer"), ("AuthServer", "AuthServer"), ("StsServer", "StsServer"),
        ("Server.Character", "CharacterServer"), ("Server.Friendship", "FriendshipServer"),
        ("Server.GroupServer", "GroupServer"), ("Server.ChatServer", "ChatServer"),
        ("API.Account", "AccountAPI"), ("API.Character", "CharacterAPI"),
    ):
        file = f"{project}/{entry}.cs"
        obj = "app" if project.startswith("API.") else "host"
        marker = f"{obj} = builder.Build();"
        edit(file, marker, marker + f"""
            var dredLifetime = (Microsoft.Extensions.Hosting.IHostApplicationLifetime)
                {obj}.Services.GetService(typeof(Microsoft.Extensions.Hosting.IHostApplicationLifetime))!;
            _ = System.Threading.Tasks.Task.Run(async () =>
            {{
                var stopFile = System.IO.Path.Combine(System.AppContext.BaseDirectory, "dred.stop");
                while (!System.IO.File.Exists(stopFile))
                    await System.Threading.Tasks.Task.Delay(200);
                dredLifetime.StopApplication();
            }});""")
        if obj == "host":
            edit(file, "Console.Title = Title;", "if (!Console.IsOutputRedirected) Console.Title = Title;")
