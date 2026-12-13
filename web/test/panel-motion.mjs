import assert from "node:assert/strict";

// Sample the browser's actual layout, including any scrolling caused by
// dialog.show() focusing its first control. Final bounds alone miss that jump.
export async function checkPanelMotion(button, opening) {
  const { steps, right, left } = await button.evaluate(async trigger => {
    const chat = document.querySelector(".conversation-workspace");
    const { left, right } = chat.parentElement.getBoundingClientRect();
    trigger.focus({ preventScroll: true });
    trigger.click();
    await new Promise(requestAnimationFrame);
    const panel = document.querySelector("dialog.sa-files");
    const motion = panel.getAnimations().filter(a => a.effect.target === panel);
    if (!motion.length) throw Error("expected an animated panel");
    motion.forEach(a => a.pause());
    const steps = [0, .25, .75, 1].map(progress => {
      for (const a of motion) a.currentTime = a.effect.getTiming().duration * progress;
      const rect = panel.getBoundingClientRect();
      return { x: rect.left, width: rect.width, scroll: chat.parentElement.scrollLeft, chat: chat.getBoundingClientRect().left };
    });
    motion.forEach(a => a.finish());
    return { left, right, steps };
  });
  if (!opening) steps.reverse();
  assert.ok(Math.abs(steps[0].x - right) <= 1, JSON.stringify(steps));
  assert.ok(Math.abs(steps.at(-1).x + steps.at(-1).width - right) <= 1);
  for (const [i, frame] of steps.entries()) {
    assert.equal(frame.scroll, 0);
    assert.ok(Math.abs(frame.chat - left) <= 1);
    if (i) assert.ok(frame.x < steps[i - 1].x, JSON.stringify(steps));
  }
}
