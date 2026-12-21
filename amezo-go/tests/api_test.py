# -*- coding: utf-8 -*-
# Go版 API/RSS 結合テスト: 一時フォルダでビルドしてサーバーを立て、投稿→API→RSSを確認する。
# 実行: python3 tests/api_test.py (go が PATH に必要)
import json, os, re, shutil, socket, subprocess, sys, tempfile, time
import urllib.error, urllib.parse, urllib.request
import xml.etree.ElementTree as ET
ROOT=os.path.dirname(os.path.dirname(os.path.abspath(__file__)))
d=tempfile.mkdtemp(prefix='amezo_go_api_')
shutil.copytree(ROOT,d,dirs_exist_ok=True,ignore=shutil.ignore_patterns('.git','tests','cloudflared','amezo'))
open(os.path.join(d,'config.ini'),'w').write('POST_INTERVAL = 0\nGLOBAL_WINDOW = 0\nRSS_INTERVAL = 0\n')
for b in ('main','zatsu','test'): os.makedirs(os.path.join(d,b),exist_ok=True)
subprocess.run(['go','build','-o','amezo','.'],cwd=d,check=True)
with socket.socket() as s: s.bind(('127.0.0.1',0)); port=s.getsockname()[1]
BASE=f'http://127.0.0.1:{port}'
srv=subprocess.Popen(['./amezo','--port',str(port)],cwd=d,stdout=subprocess.DEVNULL,stderr=subprocess.DEVNULL)
def req(path,data=None,headers=None):
    rq=urllib.request.Request(BASE+path,data=data,headers=headers or {})
    try:
        with urllib.request.urlopen(rq,timeout=15) as r: return r.status,dict(r.headers),r.read()
    except urllib.error.HTTPError as e: return e.code,dict(e.headers),e.read()
def post(f): return req('/amezo.cgi',data=urllib.parse.urlencode(f).encode())
ng=0
def chk(name,cond,extra=''):
    global ng
    print(('OK ' if cond else 'NG ')+name, '' if cond else extra)
    if not cond: ng+=1
try:
    for _ in range(60):
        try:
            if req('/style.css')[0]==200: break
        except Exception: pass
        time.sleep(0.5)
    st,hd,body=post({'folder':'main','name':'名無し#tripPW','subj':'APIテスト<題名>','comm':'本文1 https://example.com/'})
    chk('投稿',st in (200,303),str(st))
    files=[f for f in os.listdir(os.path.join(d,'main')) if re.fullmatch(r'\d+\.html',f)]
    res=files[0][:-5]
    st,hd,body=post({'folder':'main','res':res,'name':'返信者','comm':'本文2'})
    chk('返信',st in (200,303),str(st))
    st,hd,body=req('/api.cgi?boards'); data=json.loads(body)
    chk('boards',st==200 and [b['folder'] for b in data['boards']]==['main','zatsu','test'] and data['boards'][0]['threads']==1,body[:200])
    st,hd,body=req('/api.cgi?board=main'); data=json.loads(body); t=data['threads'][0]
    chk('一覧',t['thread']==res and t['title']=='APIテスト<題名>' and t['count']==2 and t['last_num']==2,body[:300])
    etag=hd.get('Etag',hd.get('ETag','')).strip('"')
    st2,_,_=req('/api.cgi?board=main',headers={'If-None-Match':f'"{etag}"'})
    chk('ETag 304',bool(etag) and st2==304,str(st2))
    st,hd,body=req(f'/api.cgi?board=main&thread={res}'); posts=json.loads(body)['posts']
    chk('全レス',[p['num'] for p in posts]==[1,2] and posts[0]['name']=='名無し' and posts[0]['trip'] and 'jump.cgi?' in posts[0]['body_html'],body[:300])
    st,hd,body=req(f'/api.cgi?board=main&thread={res}&since=1')
    chk('since',[p['num'] for p in json.loads(body)['posts']]==[2])
    open(os.path.join(d,'main',res+'.lock'),'w').close()
    st,hd,body=req(f'/api.cgi?board=main&thread={res}'); data=json.loads(body)
    chk('鍵つき403',st==403 and data['thread']['locked'] and 'posts' not in data,body[:200])
    st,hd,body=req('/rss.xml'); items=ET.fromstring(body).findall('./channel/item')
    chk('rss.xml',st==200 and len(items)==1 and items[0].findtext('title')=='APIテスト<題名>' and items[0].findtext('category')=='広場',body[:200])
    st,hd,body=req('/updates.xml'); items=ET.fromstring(body).findall('./channel/item')
    chk('updates.xml',st==200 and items[0].findtext('title')=='【2番】APIテスト<題名>',body[:200])
    for path in ('/jump_secret.txt','/main/keys.txt','/config.ini'):
        st,_,_=req(path); chk(f'配信しない {path}',st in (400,404),str(st))
finally:
    srv.terminate()
    shutil.rmtree(d,ignore_errors=True)
print('NG',ng); sys.exit(1 if ng else 0)
