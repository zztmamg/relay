import assert from 'node:assert/strict';
import {JSDOM} from 'jsdom';
import {createServer} from 'vite';

const dom=new JSDOM('<!doctype html><html><body></body></html>',{url:'http://localhost',pretendToBeVisual:true});
for(const key of ['window','document','navigator','sessionStorage','HTMLElement','HTMLInputElement','HTMLSelectElement','HTMLButtonElement','HTMLDialogElement','HTMLFormElement','Element','Node','NodeFilter','MutationObserver','Event','CustomEvent','MouseEvent','KeyboardEvent','FocusEvent','DocumentFragment','getComputedStyle'])
 Object.defineProperty(globalThis,key,{value:key==='getComputedStyle'?dom.window.getComputedStyle.bind(dom.window):dom.window[key],configurable:true,writable:true});
globalThis.IS_REACT_ACT_ENVIRONMENT=true;
globalThis.requestAnimationFrame=dom.window.requestAnimationFrame.bind(dom.window);
globalThis.cancelAnimationFrame=dom.window.cancelAnimationFrame.bind(dom.window);
class PointerEvent extends dom.window.MouseEvent {constructor(type,init={}){super(type,init);this.pointerId=init.pointerId??1;this.pointerType=init.pointerType??'mouse'}}
globalThis.PointerEvent=dom.window.PointerEvent=PointerEvent;
HTMLElement.prototype.scrollIntoView=function(){};
HTMLElement.prototype.hasPointerCapture=()=>false;
HTMLElement.prototype.setPointerCapture=()=>{};
HTMLElement.prototype.releasePointerCapture=()=>{};
globalThis.ResizeObserver=class{observe(){} unobserve(){} disconnect(){}};
const React=await import('react'),h=React.createElement;
const {render,screen,cleanup,waitFor}=await import('@testing-library/react');
const {default:userEvent}=await import('@testing-library/user-event');
const server=await createServer({server:{middlewareMode:true,hmr:false},appType:'custom',optimizeDeps:{noDiscovery:true,include:[]},logLevel:'silent'});
try{
 console.log('Loading shared controls');
 const {Select}=await server.ssrLoadModule('/src/ui/Select.tsx');
 const {Button}=await server.ssrLoadModule('/src/ui/Button.tsx');
 const {FeedbackPopover}=await server.ssrLoadModule('/src/ui/FeedbackPopover.tsx');
 let submissions=0;
 function Fixture({disabled=false}){const [value,setValue]=React.useState('');return h('form',{onSubmit:e=>{e.preventDefault();submissions++}},h('fieldset',{disabled},h(Select,{value,onValueChange:setValue,required:true,'aria-label':'执行位置'},h('option',{value:'',disabled:true},'选择位置'),h('option',{value:'local'},'本机'),h('option',{value:'offline',disabled:true},'离线主机'),h('option',{value:'remote'},'远程主机'))),h(Button,{type:'submit'},'保存'))}
 const view=render(h(Fixture)),user=userEvent.setup();
 console.log('Selection and required values');
 assert.equal(document.querySelector('form').checkValidity(),false);
 await user.click(screen.getByRole('combobox',{name:'执行位置'}));await user.click(screen.getByRole('option',{name:'本机'}));
 assert.equal(document.querySelector('form').checkValidity(),true);assert.equal(submissions,0);
 await user.click(screen.getByRole('combobox',{name:'执行位置'}));await user.keyboard('[End][Enter]');
 console.log('Keyboard and disabled state');
 assert.match(screen.getByRole('combobox',{name:'执行位置'}).textContent,/远程主机/);
 await user.click(screen.getByRole('combobox',{name:'执行位置'}));await user.keyboard('[Escape]');
 assert.equal(screen.queryByRole('listbox'),null);
 await waitFor(()=>assert.ok(document.activeElement===screen.getByRole('combobox',{name:'执行位置'})));
 view.rerender(h(Fixture,{disabled:true}));
 await waitFor(()=>assert.equal(screen.queryByRole('listbox'),null));assert.ok(screen.getByRole('combobox',{name:'执行位置'}).matches(':disabled'));
 cleanup();
 console.log('Asynchronous feedback');
 const feedback=render(h('div',null,h('input',{'aria-label':'正在编辑'}),h(FeedbackPopover,{label:'保存提示',items:[]})));
 const input=screen.getByRole('textbox');input.focus();
 feedback.rerender(h('div',null,h('input',{'aria-label':'正在编辑'}),h(FeedbackPopover,{label:'保存提示',items:[{id:'error',message:'读取失败',tone:'error'}]})));
 await screen.findByRole('alert');assert.ok(document.activeElement===input);
 await user.click(screen.getByRole('button',{name:'收起保存提示'}));
 await waitFor(()=>assert.ok(document.activeElement===screen.getByRole('button',{name:'查看保存提示'})));
 await user.keyboard('[Enter]');await screen.findByRole('alert');await user.keyboard('[Escape]');
 assert.equal(screen.queryByRole('alert'),null);
 cleanup();
 render(h('dialog',{open:true,'aria-label':'编辑设置'},h(FeedbackPopover,{label:'设置提示',items:[{id:'error',message:'失败',tone:'error'}]})));
 assert.ok((await screen.findByRole('dialog',{name:'设置提示'})).closest('dialog')===screen.getByRole('dialog',{name:'编辑设置'}));
 console.log('Shared controls: selection, required/disabled behavior, keyboard focus, stable asynchronous feedback and dialog portal passed.');
}finally{cleanup();await server.close();dom.window.close()}
