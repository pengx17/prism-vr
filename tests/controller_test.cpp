#include "../android/app/src/main/cpp/prism_controller.h"

#include <cassert>
#include <cmath>
#include <cstdio>

using namespace prism;

static StepInput makePlaying(double t, bool playing = true) {
    StepInput in;
    in.nowSec = t;
    in.dtSec = 0.016;
    in.inPlayer = true;
    in.playing = playing;
    in.posSec = 120.0;
    in.durSec = 600.0;
    in.hands[0].active = true;
    in.hands[1].active = true;
    return in;
}

static void testHudAutoHideAndPauseGuards() {
    ControllerMachine m;
    auto a0 = m.step(makePlaying(1.0));
    assert(m.mode == Mode::PlayingHud);
    assert(a0.hudJustOpened);

    m.step(makePlaying(3.9));
    assert(m.mode == Mode::PlayingHud);

    m.step(makePlaying(4.05));
    assert(m.mode == Mode::PlayingBlind);

    auto wake = makePlaying(5.0);
    wake.hands[0].menuBtn = true;
    auto aWake = m.step(wake);
    assert(m.mode == Mode::PlayingHud);
    assert(m.popoverOpen);
    assert(aWake.hudJustOpened);

    m.step(makePlaying(15.0));
    assert(m.mode == Mode::PlayingHud);

    m.setPopoverOpen(false, 15.0);
    m.step(makePlaying(18.5, false));
    assert(m.mode == Mode::PlayingHud);

    auto stutter = makePlaying(25.0, true);
    stutter.stutterAlertActive = true;
    m.step(stutter);
    assert(m.mode == Mode::PlayingHud);

    m.step(makePlaying(25.5, true));
    assert(m.mode == Mode::PlayingBlind);
}

static void testBlindTriggerWakesHudWithoutClickingButton() {
    ControllerMachine m;
    m.step(makePlaying(0.0));
    m.step(makePlaying(4.0));
    assert(m.mode == Mode::PlayingBlind);

    auto trig = makePlaying(5.0);
    trig.hands[1].trigger = true;
    trig.hands[1].hitUi = true;
    trig.hands[1].uiX = 100.0f;
    trig.hands[1].uiY = 500.0f;
    auto a1 = m.step(trig);
    assert(m.mode == Mode::PlayingHud);
    assert(a1.hudJustOpened);
    assert(!a1.uiPressed);
    assert(!a1.uiDown);

    auto stillHeld = makePlaying(5.05);
    stillHeld.hands[1].trigger = true;
    stillHeld.hands[1].hitUi = true;
    auto a2 = m.step(stillHeld);
    assert(!a2.uiPressed);
    assert(!a2.uiDown);

    m.step(makePlaying(5.10));

    auto realClick = makePlaying(5.20);
    realClick.hands[1].trigger = true;
    realClick.hands[1].hitUi = true;
    realClick.hands[1].uiX = 480.0f;
    realClick.hands[1].uiY = 520.0f;
    auto a3 = m.step(realClick);
    assert(a3.uiPressed);
    assert(a3.uiDown);
}

static void testClickingEmptyAreaAboveHudHidesUi() {
    ControllerMachine m;
    m.step(makePlaying(0.0));
    assert(m.mode == Mode::PlayingHud);

    auto emptyClick = makePlaying(0.5);
    emptyClick.hands[1].hitUi = true;
    emptyClick.hands[1].uiX = 480.0f;
    emptyClick.hands[1].uiY = 200.0f;
    emptyClick.hands[1].trigger = true;
    auto a1 = m.step(emptyClick);
    assert(m.mode == Mode::PlayingBlind);
    assert(!a1.uiPressed);
    assert(a1.hapticLight);

    m.step(makePlaying(0.7));
    auto wakeMenu = makePlaying(0.9);
    wakeMenu.hands[0].menuBtn = true;
    m.step(wakeMenu);
    assert(m.mode == Mode::PlayingHud && m.popoverOpen);

    m.step(makePlaying(1.0));
    auto clickPop = makePlaying(1.1);
    clickPop.hands[1].hitUi = true;
    clickPop.hands[1].uiX = 600.0f;
    clickPop.hands[1].uiY = 260.0f;
    clickPop.hands[1].trigger = true;
    auto aPop = m.step(clickPop);
    assert(m.mode == Mode::PlayingHud && m.popoverOpen);
    assert(aPop.uiPressed);
}

static void testGripReleaseBeforePressInvariant() {
    ControllerMachine m;
    auto start = makePlaying(0.0);
    start.hands[1].grip = true;
    auto a0 = m.step(start);
    assert(!a0.grabDragActive);

    auto stillGrip = makePlaying(0.5);
    stillGrip.hands[1].grip = true;
    assert(!m.step(stillGrip).grabDragActive);

    m.step(makePlaying(0.6));

    auto freshGrip = makePlaying(0.7);
    freshGrip.hands[1].grip = true;
    assert(m.step(freshGrip).grabDragActive);

    auto bDown = makePlaying(0.8);
    bDown.hands[1].grip = true;
    bDown.hands[1].secondaryBtn = true;
    m.step(bDown);
    auto bUp = makePlaying(0.85);
    bUp.hands[1].grip = true;
    m.step(bUp);
    assert(m.mode == Mode::PlayingBlind);

    auto wakeWithGrip = makePlaying(1.0);
    wakeWithGrip.hands[1].grip = true;
    wakeWithGrip.hands[0].menuBtn = true;
    m.step(wakeWithGrip);
    assert(m.mode == Mode::PlayingHud);
    assert(!m.step(wakeWithGrip).grabDragActive);
}

static void testSecondaryShortVsLongPress() {
    ControllerMachine m;
    m.step(makePlaying(0.0));
    m.setPopoverOpen(true, 0.1);

    auto bDown = makePlaying(0.2);
    bDown.hands[1].secondaryBtn = true;
    m.step(bDown);
    m.step(makePlaying(0.3));
    assert(m.mode == Mode::PlayingHud);
    assert(!m.popoverOpen);

    auto bDown2 = makePlaying(0.5);
    bDown2.hands[1].secondaryBtn = true;
    m.step(bDown2);
    m.step(makePlaying(0.6));
    assert(m.mode == Mode::PlayingBlind);

    auto yHold = makePlaying(1.0);
    yHold.hands[0].secondaryBtn = true;
    assert(!m.step(yHold).stopToLibrary);

    auto yMid = makePlaying(1.5);
    yMid.hands[0].secondaryBtn = true;
    assert(!m.step(yMid).stopToLibrary);

    auto yFire = makePlaying(1.85);
    yFire.hands[0].secondaryBtn = true;
    auto aFire = m.step(yFire);
    assert(aFire.stopToLibrary);
    assert(m.mode == Mode::Library);
}

static void testStickTapVsHoldScrubOnRelease() {
    ControllerMachine m;
    m.step(makePlaying(0.0));
    m.step(makePlaying(4.0));
    assert(m.mode == Mode::PlayingBlind);

    auto tap = makePlaying(5.0);
    tap.hands[1].stickX = 0.85f;
    auto aTap = m.step(tap);
    assert(!aTap.seekRel && !aTap.seekAbs);

    auto tapRel = makePlaying(5.15);
    auto aRel = m.step(tapRel);
    assert(aRel.seekRel);
    assert(std::fabs(aRel.seekRelSec - 10.0) < 0.001);
    assert(!aRel.seekAbs);

    auto holdStart = makePlaying(6.0);
    holdStart.hands[0].stickX = 1.0f;
    m.step(holdStart);

    for (int i = 1; i <= 25; i++) {
        auto frame = makePlaying(6.0 + i * 0.04);
        frame.dtSec = 0.04;
        frame.hands[0].stickX = 1.0f;
        auto af = m.step(frame);
        assert(!af.seekAbs);
        assert(!af.seekRel);
    }
    assert(m.scrubActive);
    assert(m.scrubTargetSec > 140.0);

    auto release = makePlaying(7.1);
    auto aCommit = m.step(release);
    assert(aCommit.seekAbs);
    assert(!m.scrubActive);
    assert(aCommit.seekAbsSec > 140.0);
}

static void testRecenterRequiresCenteredStickHold() {
    ControllerMachine m;
    m.step(makePlaying(0.0));

    auto offCenter = makePlaying(1.0);
    offCenter.hands[1].stickClick = true;
    offCenter.hands[1].stickX = 0.5f;
    m.step(offCenter);
    offCenter.nowSec = 2.0;
    assert(!m.step(offCenter).recenter);

    m.step(makePlaying(2.1));

    auto centered = makePlaying(2.2);
    centered.hands[1].stickClick = true;
    assert(!m.step(centered).recenter);
    centered.nowSec = 2.6;
    assert(!m.step(centered).recenter);
    centered.nowSec = 2.85;
    assert(m.step(centered).recenter);
    centered.nowSec = 3.2;
    assert(!m.step(centered).recenter);
}

static void testBlindPrimaryTogglesPlayWithoutOpeningHud() {
    ControllerMachine m;
    m.step(makePlaying(0.0));
    m.step(makePlaying(4.0));
    assert(m.mode == Mode::PlayingBlind);

    auto pressA = makePlaying(5.0);
    pressA.hands[1].primaryBtn = true;
    auto a = m.step(pressA);
    assert(a.togglePlay);
    assert(m.mode == Mode::PlayingBlind);
}

static StepInput makeLibrary(double t) {
    StepInput in;
    in.nowSec = t;
    in.dtSec = 0.016;
    in.inPlayer = false;
    in.hands[0].active = true;
    in.hands[1].active = true;
    return in;
}

static void testWindowDraggingInLibraryAndHud() {
    ControllerMachine m;
    auto libGrip = makeLibrary(1.0);
    libGrip.hands[1].grip = true;
    libGrip.hands[1].stickY = 0.8f;
    auto a1 = m.step(libGrip);
    assert(a1.grabDragActive);
    assert(a1.hapticLight);
    assert(a1.grabDistDelta > 0.0f);
    assert(!a1.uiPointerActive);

    m.step(makeLibrary(1.1));

    auto topDrag = makeLibrary(1.2);
    topDrag.hands[1].hitUi = true;
    topDrag.hands[1].uiX = 460.0f;
    topDrag.hands[1].uiY = 18.0f;
    topDrag.hands[1].trigger = true;
    auto a2 = m.step(topDrag);
    assert(a2.grabDragActive);
    assert(a2.hapticLight);

    auto topHeld = makeLibrary(1.3);
    topHeld.hands[1].hitUi = false;
    topHeld.hands[1].trigger = true;
    auto a2b = m.step(topHeld);
    assert(a2b.grabDragActive);
    assert(!a2b.hapticLight);

    m.step(makeLibrary(1.4));

    auto botDrag = makeLibrary(1.5);
    botDrag.hands[1].hitUi = true;
    botDrag.hands[1].uiX = 480.0f;
    botDrag.hands[1].uiY = 580.0f;
    botDrag.hands[1].trigger = true;
    assert(m.step(botDrag).grabDragActive);

    m.step(makeLibrary(1.6));

    auto cardClick = makeLibrary(1.7);
    cardClick.hands[1].hitUi = true;
    cardClick.hands[1].uiX = 200.0f;
    cardClick.hands[1].uiY = 260.0f;
    cardClick.hands[1].trigger = true;
    auto aCard = m.step(cardClick);
    assert(!aCard.grabDragActive);
    assert(aCard.uiPressed);

    m.step(makePlaying(2.0));
    auto hudBotDrag = makePlaying(2.1);
    hudBotDrag.hands[1].hitUi = true;
    hudBotDrag.hands[1].uiX = 480.0f;
    hudBotDrag.hands[1].uiY = 586.0f;
    hudBotDrag.hands[1].trigger = true;
    hudBotDrag.hands[1].stickY = -0.6f;
    auto aHud = m.step(hudBotDrag);
    assert(aHud.grabDragActive);
    assert(aHud.grabDistDelta < 0.0f);
    assert(!aHud.uiPressed);
}

static void testLibraryJitterLockAndDragScrollWithInertia() {
    ControllerMachine m;

    auto p0 = makeLibrary(1.0);
    p0.hands[1].hitUi = true;
    p0.hands[1].uiX = 400.0f;
    p0.hands[1].uiY = 300.0f;
    p0.hands[1].trigger = true;
    auto a0 = m.step(p0);
    assert(a0.uiPressed);
    assert(std::fabs(a0.uiX - 400.0f) < 0.01f && std::fabs(a0.uiY - 300.0f) < 0.01f);

    auto jitter = makeLibrary(1.05);
    jitter.hands[1].hitUi = true;
    jitter.hands[1].uiX = 406.0f;
    jitter.hands[1].uiY = 305.0f;
    jitter.hands[1].trigger = true;
    auto aj = m.step(jitter);
    assert(aj.uiPointerActive && aj.uiDown);
    assert(std::fabs(aj.uiX - 400.0f) < 0.01f && std::fabs(aj.uiY - 300.0f) < 0.01f);
    assert(!aj.scrollUi);

    auto rel = makeLibrary(1.10);
    rel.hands[1].hitUi = true;
    rel.hands[1].uiX = 407.0f;
    rel.hands[1].uiY = 306.0f;
    rel.hands[1].trigger = false;
    auto ar = m.step(rel);
    assert(ar.uiReleased);
    assert(std::fabs(ar.uiX - 400.0f) < 0.01f && std::fabs(ar.uiY - 300.0f) < 0.01f);

    auto d0 = makeLibrary(2.0);
    d0.hands[1].hitUi = true;
    d0.hands[1].uiX = 500.0f;
    d0.hands[1].uiY = 320.0f;
    d0.hands[1].trigger = true;
    assert(m.step(d0).uiPressed);

    auto d1 = makeLibrary(2.02);
    d1.hands[1].hitUi = true;
    d1.hands[1].uiX = 500.0f;
    d1.hands[1].uiY = 290.0f;
    d1.hands[1].trigger = true;
    auto ad1 = m.step(d1);
    assert(ad1.uiCancel);
    assert(ad1.scrollUi && ad1.scrollDy > 0.0f);
    assert(!ad1.uiPointerActive);

    auto d2 = makeLibrary(2.04);
    d2.hands[1].hitUi = true;
    d2.hands[1].uiX = 500.0f;
    d2.hands[1].uiY = 260.0f;
    d2.hands[1].trigger = true;
    auto ad2 = m.step(d2);
    assert(ad2.scrollUi && ad2.scrollDy > 0.0f);

    auto dRel = makeLibrary(2.06);
    dRel.hands[1].hitUi = true;
    dRel.hands[1].uiX = 500.0f;
    dRel.hands[1].uiY = 260.0f;
    dRel.hands[1].trigger = false;
    auto adRel = m.step(dRel);
    assert(!adRel.uiReleased);
    assert(adRel.scrollUi && adRel.scrollDy > 0.0f);

    auto stickDown = makeLibrary(3.0);
    stickDown.hands[1].stickY = -0.8f;
    auto aStick = m.step(stickDown);
    assert(aStick.scrollUi && aStick.scrollDy > 0.0f);
}

static void testBlindModeStickYAdjustsPitch() {
    ControllerMachine m;
    m.step(makePlaying(0.0));
    m.step(makePlaying(4.0));
    assert(m.mode == Mode::PlayingBlind);

    auto up = makePlaying(5.0);
    up.hands[1].stickY = 0.8f;
    auto aUp = m.step(up);
    assert(aUp.pitchDeltaDeg > 0.0f);
    assert(m.mode == Mode::PlayingBlind);

    auto down = makePlaying(5.1);
    down.hands[1].stickY = -0.8f;
    auto aDown = m.step(down);
    assert(aDown.pitchDeltaDeg < 0.0f);
}

int main() {
    testHudAutoHideAndPauseGuards();
    testBlindTriggerWakesHudWithoutClickingButton();
    testClickingEmptyAreaAboveHudHidesUi();
    testGripReleaseBeforePressInvariant();
    testSecondaryShortVsLongPress();
    testStickTapVsHoldScrubOnRelease();
    testRecenterRequiresCenteredStickHold();
    testBlindPrimaryTogglesPlayWithoutOpeningHud();
    testWindowDraggingInLibraryAndHud();
    testLibraryJitterLockAndDragScrollWithInertia();
    testBlindModeStickYAdjustsPitch();
    std::printf("ALL_CONTROLLER_TESTS_PASSED\n");
    return 0;
}
