"""Wrap a fresh private kit for Windows. The player installs both packages through Browse."""
import base64
import hashlib
import json
from pathlib import Path
import re
import shutil
import sys
from zipfile import ZipFile, ZIP_DEFLATED

def package(launcher, kit, dest):
    project = json.loads(Path(__file__).parents[1].joinpath('plugins/legacy/nexus-forever.json').read_bytes())
    saved = json.loads((kit/'profile/plugins/plugin-nexus-forever.json').read_bytes())['package']
    release = saved['release']
    plugin = base64.b64decode(saved['bytes'], validate=True)
    runtime = kit/'profile/nexus-forever/runtime'
    manifest = json.loads((runtime/'manifest.json').read_bytes())
    helper = runtime/'nexus-local.exe'
    with helper.open('rb') as f:
        digest = hashlib.file_digest(f, 'sha256').hexdigest()
    if (digest != manifest['helper_sha256'] or manifest['target'] != 'windows-x86_64'
            or helper.stat().st_size != manifest['helper_size'] or release['project'] != project['project']
            or release['version'] != project['version'] or hashlib.sha256(plugin).hexdigest() != release['file']['sha256']):
        raise ValueError('The kit does not match its manifests')
    keys = dict(re.findall(r'set "(DRED_[A-Z_]+)=([^"]+)"', (kit/'Start NexusForever.cmd').read_text()))
    release['file']['url'] = 'PREVIEW_ORIGIN/nexus.zip'
    entry = dict(id=project['project'], kind='plugin', author=project['author'], name=project['name'],
                 categories=[], summary=project['description'], description=project['overview'],
                 license=project['license'], updated_at=release['published_at'], downloads=0,
                 latest={'beta':release['version']}, state='listed', links={'source':project['source']})
    routes = {'/nexus.zip':'plugin'}
    base = '/api/v1/projects'
    path = base + '/' + entry['id']
    feed = '/nexus/' + manifest['target'] + '/'
    with dest.open('xb') as out, launcher.open('rb') as start:
        shutil.copyfileobj(start, out)
        with ZipFile(out,'w',compression=ZIP_DEFLATED,compresslevel=2) as z:
            z.write(kit/'DRED Preview.exe','desktop')
            for notice in (kit/'Notices').glob('*'):
                if notice.is_file():
                    z.write(notice,'Notices/'+notice.name)
            if (kit/'DRED-notices.txt').is_file():
                z.write(kit/'DRED-notices.txt','Notices/DRED-notices.txt')
            for url,data in [(base,dict(projects=[entry],total=1,page=1,per_page=50)),(path,entry),
                             (path+'/releases',dict(releases=[release])),(path+'/releases/'+release['version'],release)]:
                routes[url]=url[1:]+'.json'
                z.writestr(routes[url],json.dumps(data))
            for name in ('manifest.json','manifest.sig',digest):
                routes[feed+name]='server/'+name
                z.write(helper if name == digest else runtime/name, routes[feed+name])
            z.writestr('plugin',plugin)
            z.writestr('plugin.pub',keys['DRED_APP_DEV_KEY'])
            z.writestr('runtime.pub',keys['DRED_DEV_NEXUS_PUBLIC_KEY'])
            z.writestr('routes.json',json.dumps(routes))

if __name__=='__main__':
    package(*map(Path,sys.argv[1:]))
