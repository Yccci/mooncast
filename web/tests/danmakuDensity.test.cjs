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
test('medium caps one-second bursts, assigns separate rows, and caps live items',()=>{
  const list=[];
  for(let s=0;s<6;s++) for(let i=0;i<12;i++) list.push(item(s,'c'+s+'-'+i));
  const frame=player(list);
  const first=frame(0,0);
  assert.equal(first.length,3);
  assert.equal(new Set(first.map(x=>x.y)).size,3);
  assert.equal(frame(1,1001).length,6);
  assert.equal(frame(2,2002).length,9);
  assert.equal(frame(3,3003).length,12);
  assert.equal(frame(4,4004).length,12);
});
test('unlimited still prevents overlapping lanes and short-term repeated text',()=>{
  const frame=player([item(0,'same'),item(0,'same'),item(0,'other'),item(0,'top',5)],4);
  const first=frame(0,0);
  assert.equal(first.length,3);
  assert.equal(new Set(first.map(x=>x.y)).size,3);
});
test('seeking clears old active comments and does not replay skipped comments',()=>{
  const frame=player([item(0,'old'),item(3,'skipped'),item(50,'new')]);
  assert.equal(frame(0,0)[0].t,'old');
  const after=frame(50,100);
  assert.equal(after.length,1);
  assert.equal(after[0].t,'new');
});
