package dev.pengx.prismvr;

import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.Matrix;
import android.graphics.Paint;
import android.graphics.PorterDuff;
import android.graphics.RadialGradient;
import android.graphics.RectF;
import android.graphics.Shader;
import android.graphics.Typeface;
import android.text.Layout;
import android.text.StaticLayout;
import android.text.TextPaint;
import android.text.TextUtils;

import java.nio.ByteBuffer;

public final class SubtitleRenderer {
    public static final int WIDTH = 1536;
    public static final int HEIGHT = 320;
    public static final int STYLE_CLEAN = 0;
    public static final int STYLE_SCRIM = 1;
    public static final int STYLE_PILL = 2;

    private static final int[] SCRIM_COLORS = new int[]{0x8F080A10, 0x52080A10, 0x00080A10};
    private static final float[] SCRIM_STOPS = new float[]{0.0f, 0.58f, 1.0f};

    private final Bitmap bitmap;
    private final Canvas canvas;
    private final ByteBuffer pixelBuf;
    private final byte[] rgbaOut;

    private final TextPaint mainFill;
    private final TextPaint mainStroke;
    private final TextPaint subFill;
    private final TextPaint subStroke;
    private final Paint scrimPaint;
    private final RadialGradient scrimGrad;
    private final Matrix scrimMatrix;
    private final Paint pillFill;

    public SubtitleRenderer() {
        bitmap = Bitmap.createBitmap(WIDTH, HEIGHT, Bitmap.Config.ARGB_8888);
        canvas = new Canvas(bitmap);
        rgbaOut = new byte[WIDTH * HEIGHT * 4];
        pixelBuf = ByteBuffer.wrap(rgbaOut);

        Typeface mainTf = Typeface.create("sans-serif-medium", Typeface.BOLD);
        Typeface subTf = Typeface.create("sans-serif", Typeface.NORMAL);

        mainFill = new TextPaint(Paint.ANTI_ALIAS_FLAG | Paint.SUBPIXEL_TEXT_FLAG);
        mainFill.setColor(0xFFECEFF5);
        mainFill.setTextSize(44f);
        mainFill.setTypeface(mainTf);

        mainStroke = new TextPaint(mainFill);
        mainStroke.setStyle(Paint.Style.STROKE);
        mainStroke.setStrokeWidth(4.2f);
        mainStroke.setStrokeJoin(Paint.Join.ROUND);
        mainStroke.setStrokeCap(Paint.Cap.ROUND);
        mainStroke.setColor(0xB8000000);
        mainStroke.setShadowLayer(12f, 0f, 3.5f, 0xCC000000);

        subFill = new TextPaint(Paint.ANTI_ALIAS_FLAG | Paint.SUBPIXEL_TEXT_FLAG);
        subFill.setColor(0xFFCDD6E6);
        subFill.setTextSize(30f);
        subFill.setTypeface(subTf);

        subStroke = new TextPaint(subFill);
        subStroke.setStyle(Paint.Style.STROKE);
        subStroke.setStrokeWidth(3.2f);
        subStroke.setStrokeJoin(Paint.Join.ROUND);
        subStroke.setStrokeCap(Paint.Cap.ROUND);
        subStroke.setColor(0xB2000000);
        subStroke.setShadowLayer(9f, 0f, 2.5f, 0xC0000000);

        scrimGrad = new RadialGradient(0f, 0f, 1f, SCRIM_COLORS, SCRIM_STOPS, Shader.TileMode.CLAMP);
        scrimMatrix = new Matrix();
        scrimPaint = new Paint(Paint.ANTI_ALIAS_FLAG);
        scrimPaint.setStyle(Paint.Style.FILL);
        scrimPaint.setShader(scrimGrad);

        pillFill = new Paint(Paint.ANTI_ALIAS_FLAG);
        pillFill.setColor(0x80080A10);
        pillFill.setStyle(Paint.Style.FILL);
    }

    public byte[] render(String primary, String secondary) {
        return render(primary, secondary, STYLE_CLEAN);
    }

    public byte[] render(String primary, String secondary, int style) {
        String p = primary != null ? primary.trim() : "";
        String s = secondary != null ? secondary.trim() : "";
        if (p.isEmpty() && s.isEmpty()) {
            return null;
        }
        if (p.isEmpty()) {
            p = s;
            s = "";
        }

        canvas.drawColor(Color.TRANSPARENT, PorterDuff.Mode.CLEAR);

        final int maxTextW = WIDTH - 160;
        StaticLayout mainFillLayout = buildLayout(p, mainFill, maxTextW, 2);
        StaticLayout mainStrokeLayout = buildLayout(p, mainStroke, maxTextW, 2);

        StaticLayout subFillLayout = null;
        StaticLayout subStrokeLayout = null;
        if (!s.isEmpty()) {
            subFillLayout = buildLayout(s, subFill, maxTextW, 1);
            subStrokeLayout = buildLayout(s, subStroke, maxTextW, 1);
        }

        float contentW = measureMaxLineWidth(mainFillLayout);
        float contentH = mainFillLayout.getHeight();
        float gap = 0f;
        if (subFillLayout != null) {
            contentW = Math.max(contentW, measureMaxLineWidth(subFillLayout));
            gap = 8f;
            contentH += gap + subFillLayout.getHeight();
        }

        float padX = 34f;
        float padY = 18f;
        float boxW = Math.min(WIDTH - 48f, contentW + padX * 2f);
        float boxH = Math.min(HEIGHT - 36f, contentH + padY * 2f);
        float left = (WIDTH - boxW) * 0.5f;
        float bottom = HEIGHT - 22f;
        float top = Math.max(14f, bottom - boxH);
        float textTop = top + (boxH - contentH) * 0.5f;

        if (style == STYLE_SCRIM) {
            float cx = WIDTH * 0.5f;
            float cy = textTop + contentH * 0.5f;
            float rx = Math.min(WIDTH * 0.48f, contentW * 0.5f + 86f);
            float ry = Math.min(HEIGHT * 0.46f, contentH * 0.5f + 38f);
            scrimMatrix.reset();
            scrimMatrix.setScale(rx, ry);
            scrimMatrix.postTranslate(cx, cy);
            scrimGrad.setLocalMatrix(scrimMatrix);
            canvas.drawOval(cx - rx, cy - ry, cx + rx, cy + ry, scrimPaint);
        } else if (style == STYLE_PILL) {
            RectF pill = new RectF(left, top, left + boxW, bottom);
            canvas.drawRoundRect(pill, 20f, 20f, pillFill);
        }

        float layoutLeft = (WIDTH - maxTextW) * 0.5f;

        canvas.save();
        canvas.translate(layoutLeft, textTop);
        mainStrokeLayout.draw(canvas);
        mainFillLayout.draw(canvas);
        if (subFillLayout != null && subStrokeLayout != null) {
            canvas.translate(0f, mainFillLayout.getHeight() + gap);
            subStrokeLayout.draw(canvas);
            subFillLayout.draw(canvas);
        }
        canvas.restore();

        pixelBuf.rewind();
        bitmap.copyPixelsToBuffer(pixelBuf);
        return rgbaOut;
    }

    private static StaticLayout buildLayout(String text, TextPaint paint, int width, int maxLines) {
        return StaticLayout.Builder.obtain(text, 0, text.length(), paint, width)
                .setAlignment(Layout.Alignment.ALIGN_CENTER)
                .setLineSpacing(6f, 1.0f)
                .setIncludePad(false)
                .setMaxLines(maxLines)
                .setEllipsize(TextUtils.TruncateAt.END)
                .build();
    }

    private static float measureMaxLineWidth(StaticLayout layout) {
        float maxW = 0f;
        int n = layout.getLineCount();
        for (int i = 0; i < n; i++) {
            maxW = Math.max(maxW, layout.getLineWidth(i));
        }
        return maxW;
    }
}
