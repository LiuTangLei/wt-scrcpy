package dev.wt.scrcpy;

import android.app.Activity;
import android.graphics.Canvas;
import android.graphics.Paint;
import android.os.Bundle;
import android.view.Display;
import android.view.MotionEvent;
import android.view.ViewGroup;
import android.view.WindowManager;
import android.view.View;
import android.widget.FrameLayout;
import android.widget.TextView;

/** A local, permission-free target for a physical round trip through scrcpy. */
public final class ResponseActivity extends Activity {
    private TextView label;
    private int count;
    private MotionView motion;

    @Override public void onCreate(Bundle state) {
        super.onCreate(state);
        getWindow().setDecorFitsSystemWindows(false);
        setContentView(R.layout.response);
        label = findViewById(R.id.count);
        label.setText(getString(R.string.response_count, count));
        findViewById(R.id.motion).setOnClickListener(v -> startMotion());
        findViewById(R.id.finish).setOnClickListener(v -> finish());
        ((FrameLayout) findViewById(R.id.testPad)).addView(new Pad());
    }

    private void startMotion() {
        if (motion != null) return;
        Display display = getDisplay();
        if (display != null) {
            float rate = 0;
            Display.Mode current = display.getMode();
            for (Display.Mode mode : display.getSupportedModes()) {
                if (mode.getPhysicalHeight() == current.getPhysicalHeight() && mode.getPhysicalWidth() == current.getPhysicalWidth()
                        && mode.getRefreshRate() <= 120.1f) {
                    rate = Math.max(rate, mode.getRefreshRate());
                }
            }
            setRate(rate);
        }
        motion = new MotionView(this);
        motion.setOnClickListener(v -> stopMotion());
        addContentView(motion, new ViewGroup.LayoutParams(ViewGroup.LayoutParams.MATCH_PARENT, ViewGroup.LayoutParams.MATCH_PARENT));
        motion.requestFocus();
    }

    private void setRate(float rate) {
        WindowManager.LayoutParams params = getWindow().getAttributes();
        params.preferredRefreshRate = rate;
        getWindow().setAttributes(params);
    }

    private void stopMotion() {
        if (motion == null) return;
        label.setText(motion.summary());
        ((ViewGroup) motion.getParent()).removeView(motion);
        motion = null;
        setRate(0);
    }

    @Override protected void onPause() {
        stopMotion();
        super.onPause();
    }

    private final class Pad extends View {
        private final Paint ink = new Paint(Paint.ANTI_ALIAS_FLAG);

        Pad() {
            super(ResponseActivity.this);
            setContentDescription(getString(R.string.response_target));
            setClickable(true);
            setFocusable(true);
        }

        private void dot(Canvas canvas, float x, float radius, int color) {
            ink.setColor(color);
            canvas.drawCircle(x * getWidth(), getHeight() / 2f, radius, ink);
        }

        @Override protected void onDraw(Canvas canvas) {
            // The browser samples the five equally spaced cell centers with
            // one nearest-neighbor draw of the middle row.
            float u = Math.min(getWidth(), getHeight() * 2.8f);
            dot(canvas, .1f, .035f * u, 0xff008979);
            dot(canvas, .3f, .031f * u, 0xffefa62a);
            dot(canvas, .7f, .031f * u, 0xffefa62a);
            dot(canvas, .9f, .035f * u, 0xff008979);
            boolean blue = count % 2 == 0;
            dot(canvas, .5f, .155f * u, blue ? 0xffd8e7ff : 0xffffdee8);
            dot(canvas, .5f, .128f * u, blue ? 0xff246be3 : 0xffe83768);
        }

        private void react() {
            count++;
            invalidate();
            label.setText(getString(R.string.response_count, count));
        }

        @Override public boolean onTouchEvent(MotionEvent e) {
            if (e.getActionMasked() == MotionEvent.ACTION_DOWN) react();
            if (e.getActionMasked() == MotionEvent.ACTION_UP) super.performClick();
            return true;
        }

        @Override public boolean performClick() {
            react();
            super.performClick();
            return true;
        }
    }
}
