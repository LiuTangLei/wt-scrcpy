package dev.wt.scrcpy;

import android.content.Context;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.graphics.Typeface;
import android.view.View;

/** A bounded scrolling workload. Counts this view's draws, not display scanout. */
final class MotionView extends View {
    private static final long DURATION = 30_000;
    private static final int[] PALETTE = {0xff7eebc8, 0xff336ece, 0xffffb682, 0xff347f79, 0xffb9c9ef, 0xffe4896e};
    private final Paint ink = new Paint(Paint.ANTI_ALIAS_FLAG);
    private final String[] seconds = new String[31];
    private final String stop;
    private int frames;
    private long start, elapsed;

    MotionView(Context context) {
        super(context);
        setKeepScreenOn(true);
        setFocusableInTouchMode(true);
        stop = context.getString(R.string.motion_stop);
        setContentDescription(stop);
        ink.setTextAlign(Paint.Align.CENTER);
        ink.setTypeface(Typeface.create("sans-serif-medium", Typeface.NORMAL));
        for (int i = 0; i < seconds.length; i++) seconds[i] = i + " s";
    }

    String summary() {
        float duration = elapsed / 1000f;
        float fps = duration > 0 ? Math.max(0, frames - 1) / duration : 0;
        return getResources().getString(R.string.motion_summary, fps, duration);
    }

    @Override protected void onDraw(Canvas canvas) {
        if (frames == 0) start = getDrawingTime();
        elapsed = Math.max(0, getDrawingTime() - start);
        frames++;
        float w = getWidth(), h = getHeight(), unit = Math.min(w, h);
        canvas.drawColor(0xff0b2027);
        float step = unit / 6;
        float t = elapsed * .001f;
        // Time-based travel keeps the same motion speed on 60 Hz and 120 Hz.
        for (int col = 0; col * step < w; col++) {
            float travel = t * (3.7f + col % 3) * (col % 2 == 0 ? 1 : -1);
            int first = (int) Math.floor(travel);
            float x = (col + .5f) * step;
            for (int row = first; row - travel < h / step; row++) {
                float y = (row - travel + .5f) * step;
                int index = Math.floorMod(col * 7 + row * 5, PALETTE.length);
                ink.setColor(PALETTE[index]);
                if ((row & 1) == 0) {
                    canvas.drawCircle(x, y, step * .45f, ink);
                } else {
                    float a = step * .44f;
                    canvas.drawRoundRect(x-a, y-a, x+a, y+a, step * .18f, step * .18f, ink);
                }
                ink.setColor(0xff0b2027);
                float phase = t * 2.4f + index;
                float dx = (float) Math.cos(phase) * step * .24f;
                float dy = (float) Math.sin(phase) * step * .24f;
                canvas.drawCircle(x + dx, y + dy, step * .115f, ink);
            }
        }
        float cx = w / 2, cy = h / 2;
        ink.setColor(0xf210262b);
        canvas.drawRoundRect(cx - unit*.31f, cy - unit*.14f, cx + unit*.31f, cy + unit*.14f, unit*.06f, unit*.06f, ink);
        ink.setColor(0xffffffff);
        ink.setTextSize(unit * .085f);
        canvas.drawText(seconds[(int) Math.max(0, 30 - elapsed / 1000)], cx, cy, ink);
        ink.setColor(0xff8ef0d4);
        ink.setTextSize(unit * .043f);
        canvas.drawText(stop, cx, cy + .08f * unit, ink);
        if (elapsed >= DURATION) post(this::performClick);
        else postInvalidateOnAnimation();
    }
}
