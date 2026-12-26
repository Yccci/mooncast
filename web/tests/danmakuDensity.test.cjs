const { test } = require('node:test');
const assert = require('node:assert/strict');
const fs = require('node:fs');
const path = require('node:path');
const vm = require('node:vm');
const ts = require('typescript');

function load(file, deps = {}, globals = {}) {
  const src = fs.readFileSync(path.join(__dirname, '../src/danmaku', file), 'utf8');
  const out = ts.transpileModule(src, {
    compilerOptions: {module:ts.ModuleKind.CommonJS,target:ts.ScriptTarget.ES2022,jsx:ts.JsxEmit.ReactJSX},
    reportDiagnostics:true,
  });
  assert.equal(out.diagnostics.filter(d => d.category === ts.DiagnosticCategory.Error).length, 0);
  const exports = {};
  vm.runInNewContext(out.outputText, { exports, require: name => {
    if (!(name in deps)) throw new Error('missing mock: '+name);
    return deps[name];
  }, ...globals });
  return exports;
}
const style = load('style.ts');

function player(comments, density=1) {
  let frame, now=0, hook=0, started=false;
  const refs=[], effects=[], drawn=[];
  const ctx = {
    setTransform(){}, clearRect(){drawn.length=0;}, measureText(t){return {width:t.length*12};},
    strokeText(){}, fillText(t,x,y){drawn.push({t,x,y});},
  };
  const canvas = {clientWidth:1920,clientHeight:1080,parentElement:{clientWidth:1920,clientHeight:1080},style:{},getContext:()=>ctx};
  const react = {
    useRef(v) {const i=hook++; return refs[i] ?? (refs[i]={current:v});},
    useEffect(fn) {if (!started) effects.push(fn);},
  };
  const {DanmakuOverlay} = load('DanmakuOverlay.tsx', {
    react, './style':style, './useDanmaku':{colorToCss:()=> '#fff'},
    'react/jsx-runtime':{jsx:(_tag,p)=>{p.ref.current=canvas;return null;}},
  }, {
    window:{devicePixelRatio:1}, performance:{now:()=>now},
    ResizeObserver:class {observe(){} disconnect(){}},
    requestAnimationFrame:fn=>{frame=fn;return 1;}, cancelAnimationFrame(){},
  });
  return (time, ms, paused=false) => {
    now=ms;hook=0;
    DanmakuOverlay({comments,currentTime:time,paused,enabled:true,style:{...style.DEFAULT_DANMAKU_STYLE,density}});
    if (!started) {started=true;effects.forEach(fn=>fn());}
    frame(now);
    return drawn.map(x=>({...x}));
  };
}
const item=(time,text,mode=1)=>({time,text,mode,color:16777215});

test('defaults and density presets remain compatible with old settings',()=>{
  assert.equal(style.clampDanmakuStyle({fontScale:1}).density,1);
  assert.equal(style.clampDanmakuStyle({density:99}).density,4);
  assert.equal(style.DANMAKU_DENSITIES.map(p=>p.max).join(','),'5,12,20,40,Infinity');
  assert.equal(style.DANMAKU_DENSITIES.map(p=>p.rate).join(','),'1,3,5,10,Infinity');
});
test('medium spreads bursts over time, spreads lanes and keeps the live cap',()=>{
  const list=[];
  for(let s=0;s<20;s++) for(let i=0;i<12;i++) list.push(item(s,'c'+s+'-'+i));
  const frame=player(list);
  const seen=new Set(), times=[], spawnRows=[];
  const rowH=28;
  let snapshot=[];
  for(let ms=0;ms<=18000;ms+=25){
    const drawn=frame(ms/1000,ms);
    assert.ok(drawn.length<=12);
    const fresh=drawn.filter(x=>!seen.has(x.t));
    assert.ok(fresh.length<=1,'never emit a batch');
    for(const x of fresh){
      seen.add(x.t); times.push(ms);
      spawnRows.push(Math.round((x.y-8)/rowH));
      const source=Number(x.t.split('-')[0].slice(1));
      assert.ok(ms/1000-source<=1.5,'stale queued comment');
    }
    if(ms===8000) snapshot=drawn;
  }
  assert.ok(times.length>15,'sustained comments should remain continuous');
  assert.ok(times.slice(1).every((t,i)=>t-times[i]>=625),'minimum spacing');
  assert.ok(times.slice(1).every((t,i)=>t-times[i]<=1300),'avoid fill-and-drain waves');
  const adjacent=spawnRows.slice(1).filter((row,i)=>Math.abs(row-spawnRows[i])===1).length;
  assert.ok(adjacent < spawnRows.length/2,'do not walk adjacent lanes like a ladder');
  assert.ok(new Set(spawnRows).size>=8,'comments should occupy many lanes');
  const ys=snapshot.map(x=>x.y);
  assert.ok(ys.length>=8,'enough live comments to judge spread');
  assert.ok(Math.max(...ys)-Math.min(...ys)>=rowH*6,'live comments should cover the display area');
  assert.ok(new Set(ys).size>=6,'live comments should sit on separate lanes');
});
test('unlimited is still paced and prevents overlapping lanes and repeated text',()=>{
  const frame=player([item(0,'same'),item(0,'same'),item(0,'other'),item(0,'top',5)],4);
  assert.equal(frame(0,0).length,1);
  assert.equal(frame(.025,25).length,1);
  assert.equal(frame(.05,50).length,2);
  const final=frame(.1,100);
  assert.equal(final.length,3);
  assert.equal(new Set(final.map(x=>x.y)).size,3);
  assert.equal(final.filter(x=>x.t==='same').length,1);
});
test('seeking clears old active comments and does not replay skipped comments',()=>{
  const frame=player([item(0,'old'),item(3,'skipped'),item(50,'new')]);
  assert.equal(frame(0,0)[0].t,'old');
  const after=frame(50,100);
  assert.equal(after.length,1);
  assert.equal(after[0].t,'new');
});
