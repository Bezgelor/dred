# NexusForever private Windows test

Use your own WildStar build 16042 with English files. Allow at least 8 GB
of RAM and keep the unpacked folder private. The preview stores its login,
logs and saved game in the profile folder beside the executable.

1. Close DRED completely, including its tray icon. Stop other WildStar servers.
2. Extract the entire ZIP into a short folder under your Windows user profile.
   Double-click **Start NexusForever.cmd** on each run. The launcher loads
   the two test public keys. Leave the command window open while testing.
3. Open **Settings**. For the game client, select the **Client64** directory
   containing **WildStar64.exe**. Leave the preview Addons folder alone.
4. Open **NexusForever Server**, select **Check status**, then **Set up world**.
   Allow several minutes. Choose **Start server** and wait for **Running**.
5. Use **Show local login file**. Connect WildStar to **127.0.0.1** using
   the credentials in that file. Only use them on this local server.
6. Create a Novice character, enter the world, move past the starting
   platform, log out and reconnect. Confirm the character can still move.
7. Close WildStar, stop the server and choose **Back up now**. Restart it,
   create a second character, then exit and stop the server. Restore the
   first backup. Confirm only the first character remains. Restore the
   automatic safety copy and check both characters return.
8. Stop the server before closing the preview. Keep this test world separate
   from any real server. To remove it, delete the extracted test folder
   only once you no longer need the world or its backups.

Please report the first step that fails and the DRED message. Keep
Account.txt, login.json, logs, backups and game files private.
