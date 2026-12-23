// Disposable native Git + browser + Forgejo check. Only use inside a fresh runner.
import {chromium} from "playwright-core";
import assert from "node:assert/strict";
import fs from "node:fs";
import os from "node:os";
import path from "node:path";
import {spawn,execFileSync} from "node:child_process";
import {setTimeout as wait} from "node:timers/promises";
import crypto from "node:crypto";
assert.equal(process.env.GITHUB_ACTIONS,"true");
const windows=process.platform==="win32";
if(windows)process.env.GCM_INTERACTIVE="auto";
const exe=n=>windows && n==="forgejo"?"wsl.exe":path.resolve("bin",n+(windows?".exe":""));
const tmp=fs.mkdtempSync(path.join(os.tmpdir(),"dgit-"));
const forge=windows?"/tmp/dgit-forge":path.join(tmp,"forge");
const f="http://localhost:13000",d="http://127.0.0.1:18080";
const secret=()=>crypto.randomBytes(24).toString("hex");
const children=[];
const run=(prog,...args)=>execFileSync(prog,args,{cwd:tmp,encoding:"utf8",timeout:60000}).trim();
const ini=path.join(tmp,"app.ini");
const fjargs=[...(windows?["--exec","/tmp/forgejo"]:[]),"--work-path",forge,"--config",windows?"/tmp/app.ini":ini];
function fj(...args){return run(exe("forgejo"),...fjargs,...args)}
async function serve(name,url,...args){
 const file=fs.openSync(path.join(tmp,name+".log"),"w");
 const proc=spawn(exe(name),args,{cwd:tmp,stdio:["ignore",file,file]});
 children.push(proc);
 for(let n=0;n<200 && proc.exitCode===null;n++){
  try{if((await fetch(url)).ok)return;}catch{}
  await wait(100);
 }
 console.error(fs.readFileSync(path.join(tmp,name+".log"),"utf8").slice(-1200));
 throw Error(name+" did not start");
}
const cred=secret();
async function start(){
 if(!windows)fs.mkdirSync(forge);
 fs.writeFileSync(ini,`${windows?"I_AM_BEING_UNSAFE_RUNNING_AS_ROOT = true":""}
RUN_USER = ${windows?"root":os.userInfo().username}
WORK_PATH = ${forge}
[server]
HTTP_ADDR = 127.0.0.1
HTTP_PORT = 13000
ROOT_URL = ${f}/
DISABLE_SSH = true
OFFLINE_MODE = true
[database]
DB_TYPE = sqlite3
PATH = ${forge}/db.sqlite
[repository]
ROOT = ${forge}/repos
[security]
INSTALL_LOCK = true
SECRET_KEY = ${secret()}
[service]
DISABLE_REGISTRATION = true
[oauth2_client]
ENABLE_AUTO_REGISTRATION = false
ACCOUNT_LINKING = disabled
[log]
LEVEL = Warn
`);
 if(windows)run("wsl.exe","--exec","cp","app.ini","/tmp/app.ini");
 fj("migrate");
 fj("admin","user","create","--username","dred-admin","--password",secret(),"--email","admin@example.invalid","--admin","--must-change-password=false");
 const token=fj("admin","user","generate-access-token","--username","dred-admin","--token-name","dred","--scopes","all","--raw").split("\n").pop();
 const config=path.join(tmp,"dred.json");
 fs.writeFileSync(config, JSON.stringify({
  listen:"127.0.0.1:18080",base_url:d,data_dir:path.join(tmp,"data"),admins:["stub:1001"],
  forge:{url:f,token,client_secret:cred,source_id:1},
  providers:[{name:"stub",type:"oidc",label:"Bezgelor",issuer:"http://127.0.0.1:19000",client_id:"dred",client_secret:"dev-secret"}]
 }));
 await serve("oidcstub","http://127.0.0.1:19000/.well-known/openid-configuration","-addr","127.0.0.1:19000");
 await serve("dred",d+"/healthz","serve","-config",config);
 fj("admin","auth","add-oauth","--name","DRED","--provider","openidConnect","--key","forge","--secret",cred,"--skip-local-2fa","--auto-discover-url",d+"/.well-known/openid-configuration");
 await serve("forgejo",f+"/api/healthz",...fjargs,"web");
 console.log("Local DRED, stub and Forgejo ready");
}
let browser,page;
async function setup(){
 browser=await chromium.launch({channel:"chrome",headless:true});
 const ctx=await browser.newContext({permissions:["clipboard-read","clipboard-write"]});
 page=await ctx.newPage();
 page.setDefaultTimeout(9500);
 await page.goto(d+"/auth/stub/login");
 await page.click('button[value="1001"]');
 await page.waitForURL(d+"/**");
 await page.goto(d+"/account/2fa");
 const key=await page.getAttribute("#secret","data-secret");
 await page.fill("#code",run(exe("oidcstub"),"-totp",key));
 await page.click('button:has-text("Turn on")');
 await page.waitForSelector("#recovery-codes");
 await page.goto(d+"/projects/new");
 await page.fill("#name","Signal Lamp");
 await page.fill("#id","signal-lamp");
 await page.fill("#license","MIT");
 await page.check('input[value="forge"]');
 await page.check('input[value="draft"]');
 await page.click('#new-project button[type="submit"]');
 await page.click('a:has-text("Connect Git")');
 await page.click('a:has-text("Choose a forge handle")');
 await page.fill("#handle","lamp-maker");
 await page.click('button:has-text("Keep this handle")');
 await page.waitForURL(d+"/p/signal-lamp/git");
 for (const width of [360,1220]){
  await page.setViewportSize({width,height:900});
  assert(await page.evaluate(()=>document.documentElement.scrollWidth<=innerWidth),"overflow at "+width);
 }
 console.log("OIDC, 2FA, private project, owner link, handle, mobile and desktop OK");
 const selector=windows?"#manager":"#oauth";
 await page.click("pre:has("+selector+") + button");
 const text=await page.evaluate(()=>navigator.clipboard.readText());
 assert.equal(text.replaceAll("\r\n","\n"),await page.textContent(selector));
 assert(text.split("\n").every(line=>line.startsWith("git config --global ") && line.includes("credential."+f+".")));
 const shell=windows?"powershell.exe":"bash";
 const opts=windows?["-NoProfile","-NonInteractive","-Command"]:["-ec"];
 for(let n=0;n<2;n++)run(shell,...opts,text);
 const clone=(await page.textContent("#clone")).split("\n")[0];
 assert.equal(clone,"git clone "+f+"/projects/signal-lamp.git");
 if(!windows)run("git","config","--global","credential."+f+".oauthBrowser","/usr/bin/true");
 console.log("Exact copied commands applied twice, clone URL OK");
}
async function login(){
 const trace=path.join(tmp,"git.log");
 const log=fs.openSync(trace,"w");
 const proc=spawn("git",["clone",f+"/projects/signal-lamp.git"],{cwd:tmp,env:{...process.env,GCM_TRACE:"1"},stdio:["ignore",log,log]});
 children.push(proc);
 let url;
 for(let n=0;n<200;n++){
  const data=fs.readFileSync(trace,"utf8");
  url=data.match(/http:\/\/localhost:13000\/login\/oauth\/authorize\?[^\s]+/)?.[0];
  if(url)break;
  if(proc.exitCode!==null||n===199){
   console.log(data.split("\n").filter(l=>/desktop|authenticat|modes|fatal:|exception|browser|configur|error:/i.test(l)).slice(0,24));
   throw Error("No browser opened");
  }
  await wait(100);
 }
 assert.equal(new URL(url).searchParams.get("code_challenge_method"),"S256");
 await page.goto(url);
 if(await page.locator('a[href^="/user/oauth2/DRED"]').count())await page.locator('a[href^="/user/oauth2/DRED"]').first().click();
 await page.waitForSelector("#authorize-app");
 console.log("Browser sign-in via DRED reached consent with PKCE");
 await page.click("#authorize-app");
 for(let n=0;n<120&&proc.exitCode===null;n++)await wait(150);
 if(proc.exitCode!==0)console.error(fs.readFileSync(trace,"utf8").split("\n").filter(l=>/fatal:|error:/.test(l)).slice(-5));
 assert.equal(proc.exitCode,0);
 console.log("Git cloned private repository using OAuth");
 const git=(...args)=>run("git","-C","signal-lamp",...args);
 fs.writeFileSync(path.join(tmp,"signal-lamp","lamp.lua"),"-- signal lamp\n");
 git("add","lamp.lua");
 git("-c","user.name=Lamp","-c","user.email=lamp@example.invalid","commit","-m","Add Lamp");
 git("push","origin","HEAD:refs/heads/lamp-test");
 assert(git("ls-remote","origin","refs/heads/lamp-test").startsWith(git("rev-parse","HEAD")));
 console.log("PASS Git push and remote read-back with reused credentials on "+process.platform);
}
try{
 await start();
 await setup();
 try {await login()} catch (e){
  if(!windows||e.message!=="No browser opened")throw e;
  console.log("Attempt Windows Credential Store and OAuth helper");
  const key="credential."+f+".helper";
  run("git","config","--global","--replace-all",key,"");
  run("git","config","--global","--add",key,"wincred");
  run("git","config","--global","--add",key,"oauth");
  run("git","config","--global","credential."+f+".oauthClientId","a4792ccc-144e-407e-86c9-5e7d8d9c3269");
  run("git","config","--global","credential."+f+".oauthAuthURL","/login/oauth/authorize");
  run("git","config","--global","credential."+f+".oauthTokenURL","/login/oauth/access_token");
  await login();
  throw Error("Windows fallback worked instead of GCM");
 }
}catch(err){
 console.log("Page",page?.url()?.split("?")[0]);
 console.log((await page?.locator("h1, .alert, .message, .bad").allTextContents())?.join(" ").slice(0,300));
 console.error(err.message.slice(0,460),err.stack.split("\n").filter(s=>s.includes("connect-git.mjs")).slice(-3));
 process.exitCode=1;
}finally{
 await browser?.close();
 for(const p of children)p.kill();
}
