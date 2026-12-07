// Локальный эффект без изменения состояния игры.
window.SnakeBlast = (() => {
  const layer = document.createElement('canvas');
  layer.setAttribute('aria-hidden', 'true');
  layer.style.cssText = 'position:fixed;inset:0;width:100%;height:100%;pointer-events:none;z-index:1000;';
  document.body.append(layer);
  const ctx = layer.getContext('2d');
  const reduced = matchMedia('(prefers-reduced-motion: reduce)');
  let blasts = [], frame = 0, shake = null;
  const duration = 2400;
  function glow(x,y,r,alpha,hot) {
    if(r<=0||alpha<=0)return;
    const g=ctx.createRadialGradient(x,y,0,x,y,r);
    g.addColorStop(0,hot?'rgba(255,255,225,1)':'rgba(255,180,45,.8)');
    g.addColorStop(.24,'rgba(255,220,90,.95)');
    g.addColorStop(.58,'rgba(255,88,10,.65)');
    g.addColorStop(1,'rgba(180,20,0,0)');
    ctx.globalAlpha=alpha;ctx.fillStyle=g;ctx.fillRect(x-r,y-r,r*2,r*2);
  }
  function tick(now) {
    frame=0;
    const w=innerWidth,h=innerHeight,dpr=Math.min(devicePixelRatio||1,2);
    if(layer.width!==Math.round(w*dpr)||layer.height!==Math.round(h*dpr)){
      layer.width=Math.round(w*dpr);layer.height=Math.round(h*dpr);
    }
    ctx.setTransform(dpr,0,0,dpr,0,0);ctx.clearRect(0,0,w,h);
    blasts=blasts.filter(b=>now-b.start<(b.reduced?700:duration));
    for(const b of blasts){
      const age=now-b.start,t=age/duration,fade=Math.max(0,1-t);
      const x=b.x*w,y=b.y*h,R=Math.min(w,h)*.55;
      ctx.save();
      if(b.reduced){glow(x,y,R*.4,.45*(1-age/700),false);ctx.restore();continue;}

      ctx.fillStyle=`rgba(255,219,150,${.48*Math.exp(-age/110)})`;ctx.fillRect(0,0,w,h);

      for(const puff of b.smoke){
        const grow=1-Math.exp(-age/450),r=R*puff.size*grow;
        const px=x+Math.cos(puff.a)*R*.4*grow,py=y+Math.sin(puff.a)*R*.28*grow-age*.035;
        const g=ctx.createRadialGradient(px,py,0,px,py,Math.max(1,r));
        g.addColorStop(0,`rgba(57,42,37,${.5*fade})`);g.addColorStop(.6,`rgba(38,34,32,${.35*fade})`);g.addColorStop(1,'rgba(25,25,25,0)');
        ctx.fillStyle=g;ctx.fillRect(px-r,py-r,r*2,r*2);
      }
      ctx.globalCompositeOperation='lighter';
      glow(x,y,R*(.12+.9*(1-Math.exp(-age/180))),Math.exp(-age/460),true);
      for(const puff of b.smoke){
        const spread=1-Math.exp(-age/260);
        glow(x+Math.cos(puff.a)*R*.38*spread,y+Math.sin(puff.a)*R*.3*spread-age*.025,R*puff.size*(.4+spread),Math.exp(-age/380)*.7,false);
      }

      for(let i=0;i<2;i++){
        const a=age-i*110;if(a<0)continue;
        const radius=R*(1-Math.exp(-a/320))*(1+i*.22);
        ctx.globalAlpha=Math.exp(-a/310);ctx.strokeStyle=i?'#ff8b38':'#fff4bf';ctx.lineWidth=2+12*Math.exp(-a/160);
        ctx.beginPath();ctx.ellipse(x,y,radius,radius*.7,0,0,Math.PI*2);ctx.stroke();
      }
      ctx.globalAlpha=Math.exp(-age/150);ctx.fillStyle='#fff7d4';ctx.fillRect(x-R*1.6,y-2,R*3.2,4);
      for(const spark of b.sparks){
        const sec=age/1000,travel=(1-Math.exp(-sec*2.2))/2.2;
        const px=x+spark.vx*travel,py=y+spark.vy*travel+110*sec*sec;
        const alpha=Math.max(0,1-age/spark.life);if(!alpha)continue;
        ctx.globalAlpha=alpha;ctx.strokeStyle=spark.color;ctx.lineWidth=spark.size;
        ctx.beginPath();ctx.moveTo(px-spark.vx*.025*fade,py-spark.vy*.025*fade);ctx.lineTo(px,py);ctx.stroke();
      }
      ctx.globalCompositeOperation='source-over';ctx.globalAlpha=Math.max(0,1-age/1100);
      ctx.textAlign='center';ctx.textBaseline='middle';ctx.font=`900 ${Math.min(96,w*.14)}px system-ui`;
      ctx.translate(Math.max(100,Math.min(w-100,x)),Math.max(80,Math.min(h-80,y-70)));ctx.rotate(-.08);
      ctx.lineWidth=7;ctx.strokeStyle='#62220c';ctx.strokeText('БА-БАХ!',0,0);ctx.fillStyle='#fff0b0';ctx.fillText('БА-БАХ!',0,0);
      ctx.restore();
    }
    if(blasts.length)frame=requestAnimationFrame(tick);
  }
  function clear(){blasts=[];if(frame)cancelAnimationFrame(frame);frame=0;ctx.clearRect(0,0,layer.width,layer.height);shake?.cancel();shake=null;}
  function play(head,cfg){
    const board=document.getElementById('board'),rect=board.getBoundingClientRect();
    const x=rect.left+(head.x+.5)*rect.width/cfg.width,y=rect.top+(head.y+.5)*rect.height/cfg.height;
    const size=Math.min(innerWidth,innerHeight);
    const b={x:x/innerWidth,y:y/innerHeight,start:performance.now(),reduced:reduced.matches,smoke:[],sparks:[]};
    for(let i=0;i<16;i++)b.smoke.push({a:Math.random()*Math.PI*2,size:.13+Math.random()*.15});
    for(let i=0;i<150;i++){const a=Math.random()*Math.PI*2,speed=size*(.35+Math.random()*1.7);b.sparks.push({vx:Math.cos(a)*speed,vy:Math.sin(a)*speed,life:750+Math.random()*1550,size:1+Math.random()*3,color:i%3?'#ffc766':'#fff9dc'});}
    blasts.push(b);blasts=blasts.slice(-3);
    if(!b.reduced){shake?.cancel();shake=document.getElementById('board-shell').animate([
      {transform:'translate(0,0)'},{transform:'translate(-14px,9px) rotate(-.8deg)'},
      {transform:'translate(12px,-10px) rotate(.6deg)'},{transform:'translate(-9px,6px)'},
      {transform:'translate(7px,-4px)'},{transform:'translate(-3px,2px)'},{transform:'translate(0,0)'}
    ],{duration:600,easing:'ease-out'});}
    if(!frame)frame=requestAnimationFrame(tick);
  }
  document.addEventListener('visibilitychange',()=>{if(document.hidden)clear();});
  return {play,clear};
})();
