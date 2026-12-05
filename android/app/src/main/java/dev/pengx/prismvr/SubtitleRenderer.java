package dev.pengx.prismvr;

import android.graphics.Bitmap;
import android.graphics.Canvas;
import android.graphics.Color;
import android.graphics.Paint;
import android.graphics.PorterDuff;
import android.graphics.RectF;
import android.graphics.Typeface;
import android.text.Layout;
import android.text.StaticLayout;
import android.text.TextPaint;
import android.text.TextUtils;

import java.nio.ByteBuffer;

public final class SubtitleRenderer {
    public static final int WIDTH = 1536;
    public static final int HEIGHT = 320;

    private final Bitmap bitmap;
    private final Canvas canvas;
    private final ByteBuffer pixelBuf;
    private final byte[] rgbaOut;

    private final TextPaint mainFill;
    private final TextPaint mainStroke;
    private final TextPaint subFill;
    private final TextPaint subStroke;
    private final Paint bgFill;
    private final Paint bgBorder;

    public SubtitleRenderer() {
        bitmap = Bitmap.createBitmap(WIDTH, HEIGHT, Bitmap.Config.ARGB_8888);
        canvas = new Canvas(bitmap);
        rgbaOut = new byte[WIDTH * HEIGHT * 4];
        pixelBuf = ByteBuffer.wrap(rgbaOut);

        Typeface mainTf = Typeface.create("sans-serif-medium", Typeface.BOLD);
        Typeface subTf = Typeface.create("sans-serif", Typeface.NORMAL);

        mainFill = new TextPaint(Paint.ANTI_ALIAS_FLAG | Paint.SUBPIXEL_TEXT_FLAG);
        mainFill.setColor(0xFFFFFFFF);
        mainFill.setTextSize(46f);
        mainFill.setTypeface(mainTf);

        mainStroke = new TextPaint(mainFill);
        mainStroke.setStyle(Paint.Style.STROKE);
        mainStroke.setStrokeWidth(5.5f);
        mainStroke.setStrokeJoin(Paint.Join.ROUND);
        mainStroke.setColor(0xE0000000);

        subFill = new TextPaint(Paint.ANTI_ALIAS_FLAG | Paint.SUBPIXEL_TEXT_FLAG);
        subFill.setColor(0xFFD6DEEE);
        subFill.setTextSize(32f);
        subFill.setTypeface(subTf);

        subStroke = new TextPaint(subFill);
        subStroke.setStyle(Paint.Style.STROKE);
        subStroke.setStrokeWidth(4.0f);
        subStroke.setStrokeJoin(Paint.Join.ROUND);
        subStroke.setColor(0xD8000000);

        bgFill = new Paint(Paint.ANTI_ALIAS_FLAG);
        bgFill.setColor(0xA60B0E16);
        bgFill.setStyle(Paint.Style.FILL);

        bgBorder = new Paint(Paint.ANTI_ALIAS_FLAG);
        bgBorder.setColor(0x28FFFFFF);
        bgBorder.setStyle(Paint.Style.STROKE);
        bgBorder.setStrokeWidth(1.5f);
    }

    public byte[] render(String primary, String secondary) {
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

        final int maxTextW = WIDTH - 140;
        StaticLayout mainFillLayout = buildLayout(p, mainFill, maxTextW, s.isEmpty() ? 2 : 2);
        StaticLayout mainStrokeLayout = buildLayout(p, mainStroke, maxTextW, s.isEmpty() ? 2 : 2);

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

        float padX = 32f;
        float padY = 18f;
        float boxW = Math.min(WIDTH - 40f, contentW + padX * 2f);
        float boxH = Math.min(HEIGHT - 24f, contentH + padY * 2f);
        float left = (WIDTH - boxW) * 0.5f;
        float bottom = HEIGHT - 16f;
        float top = Math.max(8f, bottom - boxH);

        RectF pill = new RectF(left, top, left + boxW, bottom);
        canvas.drawRoundRect(pill, 22f, 22f, bgFill);
        canvas.drawRoundRect(pill, 22f, 22f, bgBorder);

        float textTop = top + (boxH - contentH) * 0.5f;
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
