/*! @noble/hashes 1.8.0, legacy.md5 (esbuild 0.25.12). The MIT License (MIT)

Copyright (c) 2022 Paul Miller (https://paulmillr.com)

Permission is hereby granted, free of charge, to any person obtaining a copy
of this software and associated documentation files (the “Software”), to deal
in the Software without restriction, including without limitation the rights
to use, copy, modify, merge, publish, distribute, sublicense, and/or sell
copies of the Software, and to permit persons to whom the Software is
furnished to do so, subject to the following conditions:

The above copyright notice and this permission notice shall be included in
all copies or substantial portions of the Software.

THE SOFTWARE IS PROVIDED “AS IS”, WITHOUT WARRANTY OF ANY KIND, EXPRESS OR
IMPLIED, INCLUDING BUT NOT LIMITED TO THE WARRANTIES OF MERCHANTABILITY,
FITNESS FOR A PARTICULAR PURPOSE AND NONINFRINGEMENT. IN NO EVENT SHALL THE
AUTHORS OR COPYRIGHT HOLDERS BE LIABLE FOR ANY CLAIM, DAMAGES OR OTHER
LIABILITY, WHETHER IN AN ACTION OF CONTRACT, TORT OR OTHERWISE, ARISING FROM,
OUT OF OR IN CONNECTION WITH THE SOFTWARE OR THE USE OR OTHER DEALINGS IN
THE SOFTWARE. */
function E(e){return e instanceof Uint8Array||ArrayBuffer.isView(e)&&e.constructor.name==="Uint8Array"}function l(e,...t){if(!E(e))throw new Error("Uint8Array expected");if(t.length>0&&!t.includes(e.length))throw new Error("Uint8Array expected of length "+t+", got length="+e.length)}function g(e,t=!0){if(e.destroyed)throw new Error("Hash instance has been destroyed");if(t&&e.finished)throw new Error("Hash#digest() has already been called")}function B(e,t){l(e);let n=t.outputLen;if(e.length<n)throw new Error("digestInto() expects output buffer of length at least "+n)}function p(...e){for(let t=0;t<e.length;t++)e[t].fill(0)}function d(e){return new DataView(e.buffer,e.byteOffset,e.byteLength)}function L(e,t){return e<<t|e>>>32-t>>>0}function I(e){if(typeof e!="string")throw new Error("string expected");return new Uint8Array(new TextEncoder().encode(e))}function w(e){return typeof e=="string"&&(e=I(e)),l(e),e}var x=class{};function _(e){let t=o=>e().update(w(o)).digest(),n=e();return t.outputLen=n.outputLen,t.blockLen=n.blockLen,t.create=()=>e(),t}function C(e,t,n,o){if(typeof e.setBigUint64=="function")return e.setBigUint64(t,n,o);let r=BigInt(32),f=BigInt(4294967295),s=Number(n>>r&f),i=Number(n&f),c=o?4:0,h=o?0:4;e.setUint32(t+c,s,o),e.setUint32(t+h,i,o)}function m(e,t,n){return e&t^~e&n}var b=class extends x{constructor(t,n,o,r){super(),this.finished=!1,this.length=0,this.pos=0,this.destroyed=!1,this.blockLen=t,this.outputLen=n,this.padOffset=o,this.isLE=r,this.buffer=new Uint8Array(t),this.view=d(this.buffer)}update(t){g(this),t=w(t),l(t);let{view:n,buffer:o,blockLen:r}=this,f=t.length;for(let s=0;s<f;){let i=Math.min(r-this.pos,f-s);if(i===r){let c=d(t);for(;r<=f-s;s+=r)this.process(c,s);continue}o.set(t.subarray(s,s+i),this.pos),this.pos+=i,s+=i,this.pos===r&&(this.process(n,0),this.pos=0)}return this.length+=t.length,this.roundClean(),this}digestInto(t){g(this),B(t,this),this.finished=!0;let{buffer:n,view:o,blockLen:r,isLE:f}=this,{pos:s}=this;n[s++]=128,p(this.buffer.subarray(s)),this.padOffset>r-s&&(this.process(o,0),s=0);for(let a=s;a<r;a++)n[a]=0;C(o,r-8,BigInt(this.length*8),f),this.process(o,0);let i=d(t),c=this.outputLen;if(c%4)throw new Error("_sha2: outputLen should be aligned to 32bit");let h=c/4,u=this.get();if(h>u.length)throw new Error("_sha2: outputLen bigger than state");for(let a=0;a<h;a++)i.setUint32(4*a,u[a],f)}digest(){let{buffer:t,outputLen:n}=this;this.digestInto(t);let o=t.slice(0,n);return this.destroy(),o}_cloneInto(t){t||(t=new this.constructor),t.set(...this.get());let{blockLen:n,buffer:o,length:r,finished:f,destroyed:s,pos:i}=this;return t.destroyed=s,t.finished=f,t.length=r,t.pos=i,r%n&&t.buffer.set(o),t}clone(){return this._cloneInto()}};var H=Uint32Array.from([1732584193,4023233417,2562383102,271733878,3285377520]);var k=Math.pow(2,32),D=Array.from({length:64},(e,t)=>Math.floor(k*Math.abs(Math.sin(t+1)))),y=H.slice(0,4),A=new Uint32Array(16),U=class extends b{constructor(){super(64,16,8,!0),this.A=y[0]|0,this.B=y[1]|0,this.C=y[2]|0,this.D=y[3]|0}get(){let{A:t,B:n,C:o,D:r}=this;return[t,n,o,r]}set(t,n,o,r){this.A=t|0,this.B=n|0,this.C=o|0,this.D=r|0}process(t,n){for(let i=0;i<16;i++,n+=4)A[i]=t.getUint32(n,!0);let{A:o,B:r,C:f,D:s}=this;for(let i=0;i<64;i++){let c,h,u;i<16?(c=m(r,f,s),h=i,u=[7,12,17,22]):i<32?(c=m(s,r,f),h=(5*i+1)%16,u=[5,9,14,20]):i<48?(c=r^f^s,h=(3*i+5)%16,u=[4,11,16,23]):(c=f^(r|~s),h=7*i%16,u=[6,10,15,21]),c=c+o+D[i]+A[h],o=s,s=f,f=r,r=r+L(c,u[i%4])}o=o+this.A|0,r=r+this.B|0,f=f+this.C|0,s=s+this.D|0,this.set(o,r,f,s)}roundClean(){p(A)}destroy(){this.set(0,0,0,0),p(this.buffer)}},V=_(()=>new U);export{V as md5};
/*! Bundled license information:

@noble/hashes/esm/utils.js:
  (*! noble-hashes - MIT License (c) 2022 Paul Miller (paulmillr.com) *)
*/
