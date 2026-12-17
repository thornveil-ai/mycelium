package main

// gaugeHTML is the live operator gauge served at GET /. Pure HTML+CSS+JS,
// no build step, subscribes to /mesh/convergence/stream.
const gaugeHTML = `<!doctype html>
<html lang="en"><head>
<meta charset="utf-8"><meta name="viewport" content="width=device-width,initial-scale=1">
<title>Mycelium — Observable Convergence</title>
<style>
  :root{
    --bg:#0a0e16; --panel:#111826; --line:#1e2a3d; --txt:#e6edf6; --dim:#7d8da6;
    --good:#16c79a; --warn:#ffb454; --bad:#ff5d6c; --accent:#36c5d8;
    --mono:ui-monospace,'JetBrains Mono',Menlo,Consolas,monospace;
  }
  *{box-sizing:border-box} html,body{margin:0;height:100%}
  body{background:radial-gradient(1200px 700px at 50% -10%,#10182a,var(--bg));
    color:var(--txt);font-family:ui-sans-serif,system-ui,Inter,sans-serif;
    display:flex;flex-direction:column;align-items:center;min-height:100%}
  header{margin:28px 0 6px;text-align:center}
  header h1{margin:0;font-size:20px;letter-spacing:.5px;font-weight:650}
  header .sub{color:var(--dim);font-size:12.5px;margin-top:4px}
  .wrap{display:flex;gap:26px;flex-wrap:wrap;justify-content:center;
    align-items:stretch;max-width:980px;padding:18px}
  .card{background:linear-gradient(180deg,#121a2b,var(--panel));
    border:1px solid var(--line);border-radius:16px;padding:22px 24px;
    box-shadow:0 10px 40px rgba(0,0,0,.35)}
  .dialcard{display:flex;flex-direction:column;align-items:center;min-width:360px}
  .dialwrap{position:relative;width:300px;height:300px}
  svg{transform:rotate(-90deg)}
  .ring-bg{stroke:#192439;stroke-width:18;fill:none}
  .ring-fg{stroke-width:18;fill:none;stroke-linecap:round;
    transition:stroke-dashoffset .45s cubic-bezier(.4,0,.2,1),stroke .4s}
  .center{position:absolute;inset:0;display:flex;flex-direction:column;
    align-items:center;justify-content:center;text-align:center}
  .energy{font-family:var(--mono);font-size:52px;font-weight:700;line-height:1}
  .energy small{font-size:15px;color:var(--dim);font-weight:500}
  .state{margin-top:8px;font-size:13px;font-weight:650;letter-spacing:1.5px}
  .phase{margin-top:14px;color:var(--dim);font-size:12.5px;height:16px;text-align:center}
  .side{display:flex;flex-direction:column;gap:14px;min-width:300px}
  .stat{display:flex;justify-content:space-between;align-items:center;
    padding:13px 16px;background:#0e1626;border:1px solid var(--line);border-radius:11px}
  .stat .lbl{color:var(--dim);font-size:12.5px}
  .stat .val{font-family:var(--mono);font-size:18px;font-weight:650}
  .chip{display:inline-flex;align-items:center;gap:7px;padding:3px 10px;
    border-radius:999px;font-size:12px;font-weight:650}
  .dot{width:8px;height:8px;border-radius:50%;display:inline-block}
  .peers{display:flex;gap:9px;flex-wrap:wrap;margin-top:2px}
  .peer{width:34px;height:34px;border-radius:9px;display:flex;align-items:center;
    justify-content:center;font-family:var(--mono);font-size:11px;font-weight:700;
    border:1px solid var(--line);transition:.35s}
  .peer.up{background:rgba(22,199,154,.12);color:var(--good);border-color:rgba(22,199,154,.4)}
  .peer.down{background:rgba(255,93,108,.12);color:var(--bad);border-color:rgba(255,93,108,.45)}
  .controls{display:flex;gap:10px;margin-top:6px}
  button{font:inherit;font-size:13px;font-weight:600;color:var(--txt);
    background:#15203a;border:1px solid var(--line);border-radius:9px;
    padding:9px 15px;cursor:pointer;transition:.15s}
  button:hover{border-color:var(--accent);color:#fff}
  .foot{color:var(--dim);font-size:11.5px;margin:6px 0 26px;text-align:center;max-width:760px;line-height:1.5}
  code{font-family:var(--mono);color:var(--accent)}
</style></head><body>
<header>
  <h1>Mycelium &nbsp;·&nbsp; Observable Convergence</h1>
  <div class="sub">divergence energy E &rarr; 0 means every authorized node agrees on one operational truth</div>
</header>

<div class="wrap">
  <div class="card dialcard">
    <div class="dialwrap">
      <svg width="300" height="300" viewBox="0 0 300 300">
        <circle class="ring-bg" cx="150" cy="150" r="130"></circle>
        <circle id="ring" class="ring-fg" cx="150" cy="150" r="130"
          stroke="#16c79a" stroke-dasharray="816.8" stroke-dashoffset="816.8"></circle>
      </svg>
      <div class="center">
        <div class="energy"><span id="e">0.0</span><br><small>divergence energy</small></div>
        <div class="state" id="state">CONVERGED</div>
      </div>
    </div>
    <div class="phase" id="phase">&nbsp;</div>
    <div class="controls">
      <button onclick="post('/sim/partition')">Inject partition</button>
      <button onclick="post('/sim/heal')">Heal</button>
      <button onclick="post('/sim/auto?on=true')">Auto cycle</button>
    </div>
  </div>

  <div class="side">
    <div class="stat"><span class="lbl">Connectivity k</span>
      <span class="val"><span id="k">4</span> / floor <span id="floor">3</span>
        <span class="chip" id="floorchip"><span class="dot"></span><span id="floortxt">at floor</span></span></span></div>
    <div class="stat"><span class="lbl">Survives</span>
      <span class="val" id="survives">any 2 losses</span></div>
    <div class="stat"><span class="lbl">Live peers</span>
      <span class="val"><span id="live">4</span> / <span id="total">4</span></span></div>
    <div class="stat"><span class="lbl">Est. time to agree</span>
      <span class="val" id="eta">&mdash;</span></div>
    <div class="stat" style="flex-direction:column;align-items:flex-start;gap:9px">
      <span class="lbl">Mesh nodes</span>
      <div class="peers" id="peers"></div>
    </div>
    <div class="stat"><span class="lbl">Bound guarantee</span>
      <span class="val"><span class="chip" id="assume"><span class="dot"></span><span id="assumetxt">holds</span></span></span></div>
  </div>
</div>

<div class="foot">
  Live from <code>/mesh/convergence/stream</code>. Energy = unreconciled membership/health
  distance across peers (v1). When connectivity <code>k</code> drops below the floor the
  bound is no longer guaranteed and the gauge says so — degradation is shown, not hidden.
</div>

<script>
const C=2*Math.PI*130;
const $=id=>document.getElementById(id);
function col(v){return v.assumptions_ok?(v.converged?'#16c79a':'#36c5d8'):'#ff5d6c';}
function post(u){fetch(u,{method:'POST'});}
function render(v){
  const e=v.divergence_energy, n=Math.max(0,Math.min(1,v.energy_norm||0));
  $('e').textContent=e.toFixed(1);
  const c=col(v);
  $('ring').style.stroke=c;
  $('ring').style.strokeDashoffset=(C*(1-n)).toFixed(1);
  $('state').textContent=v.converged?'CONVERGED':(v.assumptions_ok?'CONVERGING':'DEGRADED');
  $('state').style.color=c;
  $('phase').textContent=v.phase||'';
  $('k').textContent=v.connectivity_k; $('floor').textContent=v.connectivity_floor;
  $('live').textContent=v.peers_live; $('total').textContent=v.peers_total;
  $('survives').textContent='any '+Math.max(0,v.connectivity_k-1)+' loss'+((v.connectivity_k-1)===1?'':'es');
  $('eta').textContent=(v.convergence_eta_ms&&v.convergence_eta_ms>0)?
    (v.convergence_eta_ms+' ms'):(v.converged?'agreed':'—');
  const fok=v.floor_satisfied;
  $('floorchip').querySelector('.dot').style.background=fok?'#16c79a':'#ff5d6c';
  $('floortxt').textContent=fok?'satisfied':'BELOW FLOOR';
  $('floorchip').style.color=fok?'#16c79a':'#ff5d6c';
  const aok=v.assumptions_ok;
  $('assume').querySelector('.dot').style.background=aok?'#16c79a':'#ff5d6c';
  $('assumetxt').textContent=aok?'holds':'probabilistic';
  $('assume').style.color=aok?'#16c79a':'#ff5d6c';
  // peer dots
  const box=$('peers'); const tot=v.peers_total, live=v.peers_live;
  if(box.children.length!==tot){box.innerHTML='';
    for(let i=0;i<tot;i++){const d=document.createElement('div');d.className='peer';d.textContent='N'+(i+1);box.appendChild(d);}}
  [...box.children].forEach((d,i)=>{d.className='peer '+(i<live?'up':'down');});
}
const es=new EventSource('/mesh/convergence/stream');
es.onmessage=e=>{try{render(JSON.parse(e.data));}catch(_){}};
</script>
</body></html>`
