import { useEffect, useRef } from "react";

const ramp = " .:-=+*#";

// AsciiField draws a slow, drifting field of characters behind the hero.
export function AsciiField() {
  const ref = useRef<HTMLCanvasElement>(null);

  useEffect(() => {
    const canvas = ref.current;
    const ctx = canvas?.getContext("2d");
    if (!canvas || !ctx) return;
    const still = matchMedia("(prefers-reduced-motion: reduce)").matches;
    const cell = 16;
    let frame = 0;
    let visible = true;
    let last = 0;

    const draw = (t: number) => {
      const w = canvas.clientWidth;
      const h = canvas.clientHeight;
      if (canvas.width !== w || canvas.height !== h) {
        canvas.width = w;
        canvas.height = h;
      }
      ctx.clearRect(0, 0, w, h);
      ctx.font = "13px ui-monospace, Menlo, monospace";
      const s = t / 4000;
      for (let y = 0; y < h; y += cell) {
        for (let x = 0; x < w; x += cell) {
          const v = Math.sin(x / 90 + s) + Math.cos(y / 70 - s * 0.8) + Math.sin((x + y) / 140 + s * 0.6);
          const i = Math.floor(((v + 3) / 6) * ramp.length);
          const ch = ramp[Math.min(ramp.length - 1, Math.max(0, i))] ?? " ";
          if (ch === " ") continue;
          ctx.fillStyle = `rgba(111, 111, 216, ${0.08 + (i / ramp.length) * 0.22})`;
          ctx.fillText(ch, x, y + cell);
        }
      }
    };

    const loop = (t: number) => {
      if (visible && t - last > 66) {
        draw(t);
        last = t;
      }
      frame = requestAnimationFrame(loop);
    };

    const io = new IntersectionObserver(([entry]) => {
      visible = entry?.isIntersecting ?? true;
    });
    io.observe(canvas);
    if (still) draw(0);
    else frame = requestAnimationFrame(loop);
    return () => {
      cancelAnimationFrame(frame);
      io.disconnect();
    };
  }, []);

  return (
    <div aria-hidden="true">
      <canvas ref={ref} />
    </div>
  );
}
