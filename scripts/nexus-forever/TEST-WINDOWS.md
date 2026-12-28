# NexusForever private Windows test

Use your own WildStar build 16042 with English files on 64-bit Windows.
Allow at least 8 GB of RAM. This unsigned test build uses a separate DRED
profile and a temporary catalogue on your own PC. WildStar can still use
your usual game settings. This build starts with a fresh test world and a
new password. The earlier preview still opens its own world.

NexusForever uses RabbitMQ to pass messages between services. Windows may
ask about Erlang, which runs RabbitMQ. You can decline incoming network
access for this private test. The services listen on this PC only.

1. Close DRED completely, including its tray icon. Stop other WildStar servers.
2. Double-click **DRED-NexusForever-Preview-0.1.1.exe** as your usual user.
   Leave its command window open. Run this same file to return to your world.
3. Open **Settings**. For the game client, select the **Client64** directory
   containing **WildStar64.exe**. Leave the preview Addons folder alone.
4. In Settings, select **Browse DRED Plugins**. Find **NexusForever Server**,
   choose **Install beta**, review the permissions and select **Install and enable**.
   Select **Get NexusForever** and **Install helper**. On subsequent launches
   open the installed plugin directly.
5. Select **Check status**, then **Set up world**. Allow several minutes.
   Choose **Start server** and wait for **Running**. Select **Show local login file**.
   Open **Account.txt** and use the password on the third line.
   Select **Launch WildStar** in DRED. Sign in as `local@example.test`
   using that password. Never enter your online credentials.
6. Create a Novice character, enter the world, move past the starting
   platform, log out and reconnect. Confirm the character can still move.
7. Close WildStar, stop the server and choose **Back up now**. Restart it,
   move the character again, then exit and stop the server. Restore the
   first backup. Restart and confirm the original position returns. Stop
   again and restore the automatic safety copy to check the later position.
8. Stop the server before closing DRED. Once you no longer need the test
   world or its backups, remove the launcher and its private folder
   `%LOCALAPPDATA%\DRED-NexusForever-Preview-0.1.1`.

Please report the first step that fails and the DRED message. Keep
Account.txt, login.json, logs, backups and game files private.
