package dashboard

import (
	"encoding/json"
	"fmt"
	"os/exec"
	"regexp"
	"strings"
	"testing"
)

// These controls are part of the standalone contract. Cluster parity remains
// covered independently by TestClusterModeBytesMatchMain.
func TestStandaloneAccountControlsRender(t *testing.T) {
	page := string(readMode(t, "account.html", true))
	for _, id := range []string{
		"key-search", "key-state", "key-size", "keys-refresh", "key-pages",
		"custom-expiry-field", "custom-expiry", "reveal-download",
		"account-impersonation", "account-impersonation-name",
		"kpi-budget", "kpi-budget-bar", "kpi-budget-note",
	} {
		if !strings.Contains(page, `id="`+id+`"`) {
			t.Errorf("standalone account lost control %q", id)
		}
	}
	for _, want := range []string{`value="default"`, `value="custom"`, "/* ACCOUNT_KEY_CONTROLS */"} {
		if !strings.Contains(page, want) {
			t.Errorf("standalone account lost %q", want)
		}
	}
	if strings.Index(page, `id="account-impersonation"`) > strings.Index(page, `id="kpi-budget"`) {
		t.Error("impersonation banner must precede monthly budget")
	}
	cluster := string(readMode(t, "account.html", false))
	for _, standaloneOnly := range []string{`id="key-search"`, `id="reveal-download"`, `id="kpi-budget"`, `id="kpi-budget-note"`, `>Monthly budget<`, "/* ACCOUNT_KEY_CONTROLS */"} {
		if strings.Contains(cluster, standaloneOnly) {
			t.Errorf("standalone control leaked into cluster: %s", standaloneOnly)
		}
	}
}

// Match the helper substitution performed by AccountHandler.ServeAccount.
func standaloneAccountWithControls(t *testing.T) string {
	t.Helper()
	page := string(readMode(t, "account.html", true))
	var helpers []string
	for _, name := range []string{"management-key-controls.js", "management-table-controls.js"} {
		data, err := FS.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		helpers = append(helpers, string(data))
	}
	return strings.Replace(page, "/* ACCOUNT_KEY_CONTROLS */", strings.Join(helpers, "\n"), 1)
}

func TestStandaloneAccountJavaScriptSyntax(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required to check account JavaScript")
	}
	page := standaloneAccountWithControls(t)
	scripts := regexp.MustCompile(`(?s)<script\b[^>]*>(.*?)</script>`).FindAllStringSubmatch(page, -1)
	if len(scripts) == 0 {
		t.Fatal("account has no inline scripts")
	}
	for i, script := range scripts {
		t.Run(fmt.Sprint(i), func(t *testing.T) {
			cmd := exec.Command(node, "--check")
			cmd.Stdin = strings.NewReader(script[1])
			if out, err := cmd.CombinedOutput(); err != nil {
				t.Fatalf("invalid account JavaScript: %v\n%s", err, out)
			}
		})
	}
}

// Execute the actual account controller with its shared helpers. This small DOM
// models the controls used here; fetch and downloads stay local to the test.
func TestStandaloneAccountControlBehavior(t *testing.T) {
	node, err := exec.LookPath("node")
	if err != nil {
		t.Skip("node is required to exercise account controls")
	}
	page := standaloneAccountWithControls(t)
	scripts := regexp.MustCompile(`(?s)<script\b[^>]*>(.*?)</script>`).FindAllStringSubmatch(page, -1)
	var controller string
	for _, script := range scripts {
		if strings.Contains(script[1], "var state =") {
			controller = script[1]
		}
	}
	if controller == "" {
		t.Fatal("account controller not found")
	}
	payload, err := json.Marshal(map[string]string{"page": page, "controller": controller})
	if err != nil {
		t.Fatal(err)
	}
	cmd := exec.Command(node, "-e", standaloneAccountBehaviorJS)
	cmd.Stdin = strings.NewReader(string(payload))
	if out, err := cmd.CombinedOutput(); err != nil {
		t.Fatalf("standalone account behavior: %v\n%s", err, out)
	}
}

const standaloneAccountBehaviorJS = `
const assert = require('node:assert/strict');
const vm = require('node:vm');
const input = JSON.parse(require('node:fs').readFileSync(0, 'utf8'));
const flush = async () => { for(let i=0;i<8;i++) await new Promise(setImmediate); };
function setup(impersonating, pendingIdentity=false, budget={}) {
  const elements = new Map(), calls = [], downloads = [], blobs = [];
  let revokeButtons=[];
  let resolveIdentity; const identityReady = pendingIdentity ? new Promise(resolve=>{resolveIdentity=resolve;}) : Promise.resolve();
  class Element {
    constructor(id='') { this.id=id; this.value=''; this.hidden=true; this.disabled=false; this.dataset={}; this.listeners={}; this.children=[]; this.style={}; this.className=''; this.innerHTML=''; this.textContent='';
      this.classList={add:()=>{},remove:()=>{},toggle:()=>{},contains:(name)=>this.className.split(' ').includes(name)}; }
    addEventListener(type, fn) { this.listeners[type]=fn; }
    setAttribute(name,value) { this[name]=value; }
    getAttribute(name) { return this[name]; }
    removeAttribute(name) { delete this[name]; if(name==='data-key-id')delete this.dataset.keyId; }
    replaceChildren(...children) { this.children=children; }
    append(...children) { this.children.push(...children); }
    appendChild(child) { this.append(child); }
    focus() {}
    remove() {}
    click() { if(this.download) downloads.push(this); if(this.onclick) this.onclick.call(this); }
  }
  for(const match of input.page.matchAll(/\bid="([^"]+)"/g)) elements.set(match[1],new Element(match[1]));
  const get = id => { assert.ok(elements.has(id), 'missing DOM control '+id); return elements.get(id); };
  for(const [id,value] of Object.entries({'key-state':'active','key-size':'5','key-expiry':'default','range':'mtd'})) {
    if(elements.has(id))get(id).value=value;
  }
  const keys = Array.from({length:7},(_,i)=>({id:'key-'+i,name:'Laptop '+i,status:'active',expirationDate:'2099-01-01T00:00:00Z'}));
  keys.push({id:'revoked-id',name:'Old laptop',status:'revoked'}, {id:'expired-id',name:'Expired laptop',status:'expired'},
    {id:'legacy-expiry',name:'Legacy expired laptop',status:'active',expiresAt:'2000-01-01T00:00:00Z'},
    {id:'invalid-expiry',name:'Unverifiable laptop',status:'active',expirationDate:'invalid'});
  const document = {getElementById:get, querySelectorAll:(selector)=>{
    if(selector!=='[data-revoke]')return [];
    revokeButtons=Array.from(get('key-rows').innerHTML.matchAll(/data-revoke="([^"]+)" data-name="([^"]*)"/g),match=>{
      const button=new Element(); button['data-revoke']=match[1]; button['data-name']=match[2]; return button;
    });
    return revokeButtons;
  },createElement:()=>new Element(),body:new Element(),documentElement:new Element()};
  const context = {document, console, Blob, performance:{now:()=>0},requestAnimationFrame:fn=>{fn(1200);return 1;},cancelAnimationFrame:()=>{}, URLSearchParams, location:{search:'?tab=keys',href:'https://example.test/account?tab=keys',pathname:'/account'},history:{replaceState:()=>{}},
    URL:class extends URL { static createObjectURL(blob){blobs.push(blob);return 'blob:test';} static revokeObjectURL(){} },
    setTimeout:()=>1,clearTimeout:()=>{},confirm:()=>true, navigator:{clipboard:{writeText:async()=>{}}},
    window:{addEventListener:()=>{},matchMedia:()=>({matches:true})},
    fetch:async(url,opts={})=>{calls.push({url,...opts}); let data;
      if(url==='/api/v1/whoami') { await identityReady; data={user:'alice@example.test',impersonating,quota:budget.identity}; }
      else if(url==='/api/v1/me/keys'&&opts.method==='POST') data={key:'secret-key',id:'created-key'};
      else if(url==='/api/v1/me/keys') data={data:keys};
      else if(url.startsWith('/api/v1/me/usage/summary?')) data={overview:{},quota:budget.summary};
      else if(url.startsWith('/api/v1/me/usage/')) data=[];
      else if(opts.method==='DELETE') data=null;
      else throw new Error('Unexpected request '+url);
      return {ok:true,status:200,json:async()=>data};
    }};
  vm.runInNewContext(input.controller,context,{timeout:5000});
  return {get,calls,downloads,blobs,keys,resolveIdentity,revokes:()=>revokeButtons};
}
(async()=>{
  for(const [quota,value,note,width] of [
    [{limit_usd:100,spent_usd:25},'25%','$25.00 of $100.00','25%'],
    [{limit_usd:100,spent_usd:125},'125%','$125.00 of $100.00','100%'],
    [{limit_usd:100,spent_usd:0},'0%','$0.00 of $100.00','0%'],
    [{exempt:true,limit_usd:100,spent_usd:125},'Exempt','Administrator — exempt from the USD budget gate','0%'],
    [undefined,'—','no dollar budget configured','0%'],
    [{limit_usd:0,spent_usd:10},'—','no dollar budget configured','0%']
  ]) {
    const account=setup(false,false,{summary:quota}); await flush();
    account.get('tab-usage').click(); await flush();
    assert.equal(account.get('kpi-budget').textContent,value);
    assert.equal(account.get('kpi-budget-note').textContent,note);
    assert.equal(account.get('kpi-budget-bar').style.width,width);
    if(value==='125%')assert.equal(account.get('kpi-budget-bar').className,'over');
  }
  const fallback=setup(false,true,{identity:{limit_usd:80,spent_usd:20}});
  fallback.get('tab-usage').click(); await flush();
  fallback.resolveIdentity(); await flush();
  assert.equal(fallback.get('kpi-budget-note').textContent,'$20.00 of $80.00','late whoami quota refreshes missing summary quota');
  const preferred=setup(false,false,{identity:{limit_usd:80,spent_usd:20},summary:{limit_usd:200,spent_usd:100}}); await flush();
  preferred.get('tab-usage').click(); await flush();
  assert.equal(preferred.get('kpi-budget-note').textContent,'$100.00 of $200.00','usage summary quota takes precedence');
  const changingQuota={summary:{limit_usd:100,spent_usd:150}};
  const changing=setup(false,false,changingQuota); await flush();
  changing.get('tab-usage').click(); await flush();
  changingQuota.summary={exempt:true}; changing.get('tab-usage').click(); await flush();
  assert.equal(changing.get('kpi-budget').textContent,'Exempt');
  assert.equal(changing.get('kpi-budget-bar').className,'','exempt clears over-limit styling');
  changingQuota.summary=undefined; changing.get('tab-usage').click(); await flush();
  assert.equal(changing.get('kpi-budget-note').textContent,'no dollar budget configured','missing quota clears stale allowance');
  assert.equal(changing.get('kpi-budget-bar').style.width,'0%');
  const normal=setup(false); await flush();
  const {get,calls}=normal;
  const countRows=()=> (get('key-rows').innerHTML.match(/<tr\b/g)||[]).length;
  assert.equal(countRows(),5,'initial page must honor the selected page size and active filter');
  assert.match(get('key-rows').innerHTML,/<tr data-key-id="key-0">/,'rows expose their key metadata ID');
  assert.match(get('key-rows').innerHTML,/remaining/,'expiry is rendered as remaining time');
  const next=get('key-pages').children.find(el=>el.textContent==='Next');
  assert.ok(next&&!next.disabled,'next page is available'); next.click();
  assert.equal(countRows(),2,'next page shows the remaining active keys');
  get('key-search').value='Laptop 0'; get('key-search').listeners.input();
  assert.equal(countRows(),1,'search resets the page offset');
  assert.match(get('key-rows').innerHTML,/Laptop 0/);
  get('key-search').value=''; get('key-state').value='revoked'; get('key-state').listeners.change();
  assert.match(get('key-rows').innerHTML,/Old laptop/);
  assert.doesNotMatch(get('key-rows').innerHTML,/data-revoke=/,'revoked key has no revoke action');
  get('key-state').value='expired'; get('key-state').listeners.change();
  assert.match(get('key-rows').innerHTML,/Legacy expired laptop/,'expiresAt metadata is recognized');
  assert.equal(countRows(),2,'expired status includes explicit and elapsed expiry');
  const beforeRefresh=calls.length; get('keys-refresh').click(); await flush();
  assert.equal(calls.length,beforeRefresh+1,'refresh reloads keys');
  get('key-state').value='active'; get('key-state').listeners.change();
  get('key-size').value='20'; get('key-size').listeners.change();
  assert.equal(countRows(),7,'row-size changes show all matching keys');
  assert.equal(normal.revokes().length,7,'owner can revoke active keys');
  normal.revokes()[0].click();
  get('revoke-confirm').click(); get('revoke-confirm').click(); await flush();
  const deletes=calls.filter(call=>call.method==='DELETE');
  assert.equal(deletes.length,1,'pending revoke cannot issue a second request');
  assert.equal(deletes[0].url,'/api/v1/me/keys/key-0');
  get('create-btn').click();
  assert.equal(get('key-expiry').value,'default','new keys use deployment policy');
  get('key-expiry').value='custom'; get('key-expiry').onchange.call(get('key-expiry'));
  assert.equal(get('custom-expiry-field').hidden,false,'custom duration input becomes visible');
  get('custom-expiry').value='48h'; get('key-name').value='Work laptop';
  get('create-submit').click(); get('create-submit').click(); await flush();
  const creates=calls.filter(call=>call.method==='POST');
  assert.equal(creates.length,1,'pending create cannot issue a second key');
  assert.deepEqual(JSON.parse(creates[0].body),{name:'Work laptop',expiresIn:'48h'});
  get('reveal-download').click();
  assert.equal(normal.downloads[0].download,'alice-example-test-Work-laptop-pricetag.key');
  assert.equal(await normal.blobs[0].text(),'secret-key\n','download contains the issued key');
  get('reveal-done').click(); get('reveal-download').click();
  assert.equal(normal.downloads.length,1,'cleared secret cannot be downloaded again');
  normal.keys.length=0; get('keys-refresh').click(); await flush();
  assert.match(get('key-pages').children.find(el=>el.className==='page-label').textContent,/Page 1 of 1/,'empty refresh clears the pager');
  assert.ok(get('key-pages').children.filter(el=>el.textContent==='Next'||el.textContent==='Previous').every(el=>el.disabled));
  const pending=setup(false,true); await flush();
  pending.get('key-name').value='Too early'; pending.get('create-submit').click(); pending.get('revoke-confirm').click(); await flush();
  assert.equal(pending.calls.filter(call=>call.method==='POST'||call.method==='DELETE').length,0,'mutations wait for identity verification');
  pending.resolveIdentity(); await flush();
  assert.equal(pending.get('create-btn').disabled,false,'verified owner can create keys');
  const readonly=setup(true); await flush();
  assert.equal(readonly.get('account-impersonation').hidden,false,'impersonation is visible');
  assert.equal(readonly.get('account-impersonation-name').textContent,'alice@example.test');
  assert.equal(readonly.get('create-btn').disabled,true,'impersonated account cannot create keys');
  assert.doesNotMatch(readonly.get('key-rows').innerHTML,/data-revoke=/,'impersonated account has no revoke actions');
  readonly.get('key-name').value='Forbidden';
  readonly.get('create-submit').click(); readonly.get('revoke-confirm').click(); await flush();
  assert.equal(readonly.calls.filter(call=>call.method==='POST'||call.method==='DELETE').length,0,'mutation handlers reject impersonation');
})().catch(error=>{console.error(error);process.exitCode=1;});
`
