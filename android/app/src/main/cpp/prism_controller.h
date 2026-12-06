#pragma once

#include <cmath>

namespace prism {

enum class Mode : int {
    Library = 0,
    PlayingBlind = 1,
    PlayingHud = 2,
};

enum class Hand : int {
    Left = 0,
    Right = 1,
};

struct HandInput {
    bool active = false;
    bool trigger = false;
    bool grip = false;
    bool primaryBtn = false;
    bool secondaryBtn = false;
    bool menuBtn = false;
    bool stickClick = false;
    float stickX = 0.0f;
    float stickY = 0.0f;
    bool hitUi = false;
    float uiX = 0.0f;
    float uiY = 0.0f;
};

struct StepInput {
    double nowSec = 0.0;
    double dtSec = 0.0;
    bool inPlayer = false;
    bool playing = false;
    double posSec = 0.0;
    double durSec = 0.0;
    bool stutterAlertActive = false;
    HandInput hands[2];
};

struct StepAction {
    bool togglePlay = false;
    bool stopToLibrary = false;
    bool recenter = false;
    bool seekAbs = false;
    double seekAbsSec = 0.0;
    bool seekRel = false;
    double seekRelSec = 0.0;
    bool uiBack = false;
    bool scrollUi = false;
    float scrollDy = 0.0f;
    bool uiPointerActive = false;
    float uiX = 0.0f;
    float uiY = 0.0f;
    bool uiDown = false;
    bool uiPressed = false;
    bool uiReleased = false;
    bool uiCancel = false;
    bool grabDragActive = false;
    float grabDistDelta = 0.0f;
    float videoDistDelta = 0.0f;
    float pitchDeltaDeg = 0.0f;
    bool hudJustOpened = false;
    bool hapticLight = false;
};

struct ControllerMachine {
    static constexpr double kAutoHideSec = 3.0;
    static constexpr double kExitHoldSec = 0.8;
    static constexpr double kRecenterHoldSec = 0.6;
    static constexpr double kScrubHoldSec = 0.3;
    static constexpr double kTapSeekSec = 10.0;
    static constexpr double kScrubSpeedSecPerSec = 45.0;
    static constexpr float kStickEngage = 0.55f;
    static constexpr float kStickRelease = 0.30f;
    static constexpr float kScrollDeadzone = 0.20f;
    static constexpr float kJitterDeadzonePt = 12.0f;
    static constexpr float kDragScrollStartPt = 12.0f;
    static constexpr float kScrollInertiaDecay = 7.5f;

    Mode mode = Mode::Library;
    Hand activeHand = Hand::Right;
    bool popoverOpen = false;
    bool scrubActive = false;
    double scrubTargetSec = 0.0;
    double lastInteractionSec = 0.0;

    bool wasInPlayer = false;
    bool prevTrigger[2] = {false, false};
    bool prevGrip[2] = {false, false};
    bool prevPrimary[2] = {false, false};
    bool prevSecondary[2] = {false, false};
    bool prevMenu[2] = {false, false};
    bool prevStickClick[2] = {false, false};

    bool requireTriggerRelease = false;
    bool requireGripRelease = false;

    bool secHoldActive = false;
    int secHoldHand = 1;
    double secHoldStartSec = 0.0;
    bool secHoldFired = false;

    bool recenterHoldActive = false;
    int recenterHoldHand = 1;
    double recenterHoldStartSec = 0.0;
    bool recenterHoldFired = false;

    bool stickDeflected = false;
    int stickHand = 1;
    int stickDir = 0;
    double stickStartSec = 0.0;

    float lastUiX = -1.0f;
    float lastUiY = -1.0f;
    bool triggerDrag = false;
    int triggerDragHand = 1;
    bool prevGrabActive = false;

    bool pressLockActive = false;
    int pressLockHand = 1;
    float pressStartX = 0.0f;
    float pressStartY = 0.0f;
    bool dragScrollActive = false;
    int dragScrollHand = 1;
    float dragScrollLastY = 0.0f;
    float scrollVelY = 0.0f;

    void setPopoverOpen(bool open, double nowSec) {
        if (mode == Mode::PlayingHud) {
            popoverOpen = open;
            lastInteractionSec = nowSec;
        }
    }

    void togglePopover(double nowSec) {
        if (mode == Mode::PlayingHud) {
            popoverOpen = !popoverOpen;
            lastInteractionSec = nowSec;
        } else if (mode == Mode::PlayingBlind) {
            mode = Mode::PlayingHud;
            popoverOpen = true;
            lastInteractionSec = nowSec;
        }
    }

    void hideHud(double nowSec, bool anyGripHeld) {
        if (mode == Mode::PlayingHud) {
            mode = Mode::PlayingBlind;
            popoverOpen = false;
            requireGripRelease = anyGripHeld;
            lastInteractionSec = nowSec;
        }
    }

    StepAction step(const StepInput& in) {
        StepAction act;
        const bool anyGrip = (in.hands[0].active && in.hands[0].grip) ||
                             (in.hands[1].active && in.hands[1].grip);
        const bool anyTrigger = (in.hands[0].active && in.hands[0].trigger) ||
                                (in.hands[1].active && in.hands[1].trigger);

        if (!anyGrip) requireGripRelease = false;
        if (!anyTrigger) requireTriggerRelease = false;

        if (!in.inPlayer) {
            mode = Mode::Library;
            popoverOpen = false;
            scrubActive = false;
            stickDeflected = false;
            secHoldActive = false;
            secHoldFired = false;
            wasInPlayer = false;
        } else if (!wasInPlayer) {
            mode = Mode::PlayingHud;
            popoverOpen = false;
            scrubActive = false;
            stickDeflected = false;
            secHoldActive = false;
            secHoldFired = false;
            triggerDrag = false;
            pressLockActive = false;
            dragScrollActive = false;
            scrollVelY = 0.0f;
            lastInteractionSec = in.nowSec;
            requireTriggerRelease = anyTrigger;
            requireGripRelease = anyGrip;
            act.hudJustOpened = true;
            wasInPlayer = true;
        }

        for (int h = 0; h < 2; h++) {
            const HandInput& hi = in.hands[h];
            if (!hi.active) continue;
            bool trigEdge = hi.trigger && !prevTrigger[h];
            bool gripEdge = hi.grip && !prevGrip[h];
            bool priEdge = hi.primaryBtn && !prevPrimary[h];
            bool secEdge = hi.secondaryBtn && !prevSecondary[h];
            bool menuEdge = hi.menuBtn && !prevMenu[h];
            bool stickEdge = hi.stickClick && !prevStickClick[h];
            bool stickMoved = std::fabs(hi.stickX) > kStickEngage || std::fabs(hi.stickY) > kStickEngage;
            if (trigEdge || gripEdge || priEdge || secEdge || menuEdge || stickEdge || stickMoved) {
                activeHand = static_cast<Hand>(h);
            }
        }
        int ah = static_cast<int>(activeHand);
        if (!in.hands[ah].active && in.hands[1 - ah].active) {
            activeHand = static_cast<Hand>(1 - ah);
            ah = 1 - ah;
        }

        handleRecenterHold(in, act);

        if (mode == Mode::Library) {
            stepLibrary(in, ah, act);
        } else {
            stepPlayback(in, ah, anyGrip, act);
        }

        if (act.grabDragActive && !prevGrabActive) {
            act.hapticLight = true;
        }
        prevGrabActive = act.grabDragActive;

        for (int h = 0; h < 2; h++) {
            const HandInput& hi = in.hands[h];
            prevTrigger[h] = hi.active && hi.trigger;
            prevGrip[h] = hi.active && hi.grip;
            prevPrimary[h] = hi.active && hi.primaryBtn;
            prevSecondary[h] = hi.active && hi.secondaryBtn;
            prevMenu[h] = hi.active && hi.menuBtn;
            prevStickClick[h] = hi.active && hi.stickClick;
        }
        return act;
    }

private:
    bool hitPlaybackPanel(float x, float y) const {
        if (x >= 112.0f && x <= 848.0f && y >= 436.0f && y <= 600.0f) {
            return true;
        }
        if (popoverOpen && x >= 356.0f && x <= 848.0f && y >= 24.0f && y <= 452.0f) {
            return true;
        }
        return false;
    }

    bool isPlaybackSliderZone(float x, float y) const {
        if (x >= 180.0f && x <= 780.0f && y >= 500.0f && y <= 562.0f) {
            return true;
        }
        if (popoverOpen && x >= 440.0f && x <= 760.0f && y >= 210.0f && y <= 420.0f) {
            return true;
        }
        return false;
    }

    static bool inLibraryScrollArea(float x, float y) {
        return x >= 208.0f && x <= 948.0f && y >= 78.0f && y <= 564.0f;
    }

    void handleRecenterHold(const StepInput& in, StepAction& act) {
        if (recenterHoldActive) {
            const HandInput& hi = in.hands[recenterHoldHand];
            bool centered = std::fabs(hi.stickX) < kStickRelease && std::fabs(hi.stickY) < kStickRelease;
            if (!hi.active || !hi.stickClick || !centered) {
                recenterHoldActive = false;
                recenterHoldFired = false;
            } else if (!recenterHoldFired && (in.nowSec - recenterHoldStartSec) >= kRecenterHoldSec) {
                recenterHoldFired = true;
                act.recenter = true;
                act.hapticLight = true;
                lastInteractionSec = in.nowSec;
            }
            return;
        }
        for (int h = 0; h < 2; h++) {
            const HandInput& hi = in.hands[h];
            if (!hi.active) continue;
            bool centered = std::fabs(hi.stickX) < kStickRelease && std::fabs(hi.stickY) < kStickRelease;
            if (hi.stickClick && !prevStickClick[h] && centered) {
                recenterHoldActive = true;
                recenterHoldHand = h;
                recenterHoldStartSec = in.nowSec;
                recenterHoldFired = false;
                break;
            }
        }
    }

    void stepLibrary(const StepInput& in, int ah, StepAction& act) {
        const HandInput& hi = in.hands[ah];
        const bool gripDrag = hi.active && hi.grip && !requireGripRelease;
        if (triggerDrag) {
            const HandInput& dh = in.hands[triggerDragHand];
            if (!dh.active || !dh.trigger) {
                triggerDrag = false;
            }
        } else if (hi.active && hi.hitUi && hi.trigger && !prevTrigger[ah] && !requireTriggerRelease) {
            bool topBar = (hi.uiY >= 0.0f && hi.uiY <= 28.0f && hi.uiX >= 220.0f && hi.uiX <= 740.0f);
            bool bottomBar = (hi.uiY >= 566.0f && hi.uiY <= 600.0f && hi.uiX >= 280.0f && hi.uiX <= 680.0f);
            if (topBar || bottomBar) {
                triggerDrag = true;
                triggerDragHand = ah;
                pressLockActive = false;
                dragScrollActive = false;
                scrollVelY = 0.0f;
            }
        }

        if (gripDrag || triggerDrag) {
            act.grabDragActive = true;
            pressLockActive = false;
            dragScrollActive = false;
            scrollVelY = 0.0f;
            const HandInput& dh = triggerDrag ? in.hands[triggerDragHand] : hi;
            if (std::fabs(dh.stickY) > kScrollDeadzone) {
                act.grabDistDelta = dh.stickY * static_cast<float>(in.dtSec) * 1.1f;
            }
            return;
        }

        if (dragScrollActive) {
            const HandInput& dh = in.hands[dragScrollHand];
            if (!dh.active || !dh.trigger) {
                dragScrollActive = false;
                pressLockActive = false;
            } else if (dh.hitUi) {
                float dyPt = dh.uiY - dragScrollLastY;
                dragScrollLastY = dh.uiY;
                float step = -dyPt * 1.15f;
                if (std::fabs(step) > 0.01f) {
                    act.scrollUi = true;
                    act.scrollDy = step;
                    float dt = static_cast<float>(in.dtSec > 0.004 ? in.dtSec : 0.004);
                    float instVel = step / dt;
                    scrollVelY = scrollVelY * 0.65f + instVel * 0.35f;
                }
            }
        } else if (hi.active && hi.hitUi) {
            float repX = hi.uiX;
            float repY = hi.uiY;
            const bool trigPressed = !requireTriggerRelease && hi.trigger && !prevTrigger[ah];
            const bool trigReleased = !requireTriggerRelease && !hi.trigger && prevTrigger[ah];
            const bool trigDown = !requireTriggerRelease && hi.trigger;

            if (trigPressed) {
                pressLockActive = true;
                pressLockHand = ah;
                pressStartX = hi.uiX;
                pressStartY = hi.uiY;
                scrollVelY = 0.0f;
            } else if (pressLockActive && pressLockHand == ah && trigDown) {
                float dx = hi.uiX - pressStartX;
                float dy = hi.uiY - pressStartY;
                float dist = std::hypot(dx, dy);
                if (inLibraryScrollArea(pressStartX, pressStartY) && std::fabs(dy) >= kDragScrollStartPt) {
                    dragScrollActive = true;
                    dragScrollHand = ah;
                    dragScrollLastY = hi.uiY;
                    pressLockActive = false;
                    act.uiCancel = true;
                    act.scrollUi = true;
                    float step = -dy * 1.15f;
                    act.scrollDy = step;
                    float dt = static_cast<float>(in.dtSec > 0.004 ? in.dtSec : 0.004);
                    scrollVelY = step / dt;
                } else if (dist < kJitterDeadzonePt) {
                    repX = pressStartX;
                    repY = pressStartY;
                } else {
                    pressLockActive = false;
                }
            } else if (pressLockActive && pressLockHand == ah && trigReleased) {
                float dist = std::hypot(hi.uiX - pressStartX, hi.uiY - pressStartY);
                if (dist < kJitterDeadzonePt) {
                    repX = pressStartX;
                    repY = pressStartY;
                }
                pressLockActive = false;
            } else if (!trigDown) {
                pressLockActive = false;
            }

            if (!dragScrollActive) {
                act.uiPointerActive = true;
                act.uiX = repX;
                act.uiY = repY;
                if (!requireTriggerRelease) {
                    act.uiDown = hi.trigger;
                    act.uiPressed = trigPressed;
                    act.uiReleased = trigReleased;
                }
            }
        } else {
            pressLockActive = false;
        }

        for (int h = 0; h < 2; h++) {
            const HandInput& cur = in.hands[h];
            if (!cur.active) continue;
            if (cur.secondaryBtn && !prevSecondary[h]) {
                act.uiBack = true;
            }
            if (std::fabs(cur.stickY) > kScrollDeadzone && !act.scrollUi) {
                scrollVelY = 0.0f;
                act.scrollUi = true;
                act.scrollDy = -cur.stickY * static_cast<float>(in.dtSec) * 520.0f;
            }
        }

        if (!dragScrollActive && !act.scrollUi && std::fabs(scrollVelY) > 15.0f) {
            act.scrollUi = true;
            act.scrollDy = scrollVelY * static_cast<float>(in.dtSec);
            scrollVelY *= std::exp(-kScrollInertiaDecay * static_cast<float>(in.dtSec));
            if (std::fabs(scrollVelY) <= 15.0f) {
                scrollVelY = 0.0f;
            }
        }
    }

    void stepPlayback(const StepInput& in, int ah, bool anyGrip, StepAction& act) {
        for (int h = 0; h < 2; h++) {
            const HandInput& hi = in.hands[h];
            if (!hi.active) continue;
            if (hi.primaryBtn && !prevPrimary[h]) {
                act.togglePlay = true;
                act.hapticLight = true;
                lastInteractionSec = in.nowSec;
            }
            if (hi.menuBtn && !prevMenu[h]) {
                if (mode == Mode::PlayingBlind) {
                    mode = Mode::PlayingHud;
                    popoverOpen = true;
                    act.hudJustOpened = true;
                    requireGripRelease = anyGrip;
                } else {
                    popoverOpen = !popoverOpen;
                }
                act.hapticLight = true;
                lastInteractionSec = in.nowSec;
            }
        }

        handleSecondaryButton(in, anyGrip, act);
        if (act.stopToLibrary) {
            mode = Mode::Library;
            popoverOpen = false;
            scrubActive = false;
            stickDeflected = false;
            return;
        }

        if (!(mode == Mode::PlayingBlind && anyGrip && !requireGripRelease)) {
            handleStickSeek(in, act);
        }

        const HandInput& hi = in.hands[ah];
        if (mode == Mode::PlayingBlind) {
            bool blindGripHeld = false;
            if (!requireGripRelease) {
                for (int h = 0; h < 2; h++) {
                    const HandInput& cur = in.hands[h];
                    if (cur.active && cur.grip) {
                        blindGripHeld = true;
                        if (std::fabs(cur.stickY) > kScrollDeadzone) {
                            act.videoDistDelta = cur.stickY * static_cast<float>(in.dtSec) * 1.6f;
                        }
                        break;
                    }
                }
            }
            if (!blindGripHeld && !scrubActive && !stickDeflected) {
                for (int h = 0; h < 2; h++) {
                    const HandInput& cur = in.hands[h];
                    if (cur.active && std::fabs(cur.stickY) > 0.35f && std::fabs(cur.stickY) > std::fabs(cur.stickX)) {
                        act.pitchDeltaDeg = cur.stickY * static_cast<float>(in.dtSec) * 38.0f;
                        break;
                    }
                }
            }
            for (int h = 0; h < 2; h++) {
                const HandInput& cur = in.hands[h];
                if (cur.active && cur.trigger && !prevTrigger[h] && !requireTriggerRelease) {
                    mode = Mode::PlayingHud;
                    popoverOpen = false;
                    lastInteractionSec = in.nowSec;
                    requireTriggerRelease = true;
                    requireGripRelease = anyGrip;
                    act.hudJustOpened = true;
                    act.hapticLight = true;
                    break;
                }
            }
            return;
        }

        const bool gripDrag = hi.active && hi.grip && !requireGripRelease;
        if (triggerDrag) {
            const HandInput& dh = in.hands[triggerDragHand];
            if (!dh.active || !dh.trigger) {
                triggerDrag = false;
            }
        } else if (hi.active && hi.hitUi && hi.trigger && !prevTrigger[ah] && !requireTriggerRelease) {
            if (hi.uiY >= 572.0f && hi.uiY <= 600.0f && hi.uiX >= 320.0f && hi.uiX <= 640.0f) {
                triggerDrag = true;
                triggerDragHand = ah;
            }
        }

        if (gripDrag || triggerDrag) {
            act.grabDragActive = true;
            pressLockActive = false;
            const HandInput& dh = triggerDrag ? in.hands[triggerDragHand] : hi;
            if (std::fabs(dh.stickY) > kScrollDeadzone) {
                act.grabDistDelta = dh.stickY * static_cast<float>(in.dtSec) * 0.9f;
            }
            lastInteractionSec = in.nowSec;
            return;
        }

        const bool hitVisiblePanel = hi.active && hi.hitUi && hitPlaybackPanel(hi.uiX, hi.uiY);
        if (hitVisiblePanel) {
            float repX = hi.uiX;
            float repY = hi.uiY;
            const bool trigPressed = !requireTriggerRelease && hi.trigger && !prevTrigger[ah];
            const bool trigReleased = !requireTriggerRelease && !hi.trigger && prevTrigger[ah];
            const bool trigDown = !requireTriggerRelease && hi.trigger;

            if (trigPressed && !isPlaybackSliderZone(hi.uiX, hi.uiY)) {
                pressLockActive = true;
                pressLockHand = ah;
                pressStartX = hi.uiX;
                pressStartY = hi.uiY;
            } else if (pressLockActive && pressLockHand == ah && (trigDown || trigReleased)) {
                float dist = std::hypot(hi.uiX - pressStartX, hi.uiY - pressStartY);
                if (dist < kJitterDeadzonePt) {
                    repX = pressStartX;
                    repY = pressStartY;
                } else {
                    pressLockActive = false;
                }
                if (trigReleased) {
                    pressLockActive = false;
                }
            } else if (!trigDown) {
                pressLockActive = false;
            }

            act.uiPointerActive = true;
            act.uiX = repX;
            act.uiY = repY;
            if (std::fabs(repX - lastUiX) > 4.0f || std::fabs(repY - lastUiY) > 4.0f) {
                lastUiX = repX;
                lastUiY = repY;
                lastInteractionSec = in.nowSec;
            }
            if (!requireTriggerRelease) {
                act.uiDown = hi.trigger;
                act.uiPressed = trigPressed;
                act.uiReleased = trigReleased;
                if (act.uiDown || act.uiPressed || act.uiReleased) {
                    lastInteractionSec = in.nowSec;
                }
            }
        } else if (hi.active && hi.trigger && !prevTrigger[ah] && !requireTriggerRelease) {
            pressLockActive = false;
            mode = Mode::PlayingBlind;
            popoverOpen = false;
            requireTriggerRelease = true;
            requireGripRelease = anyGrip;
            act.hapticLight = true;
            return;
        } else {
            pressLockActive = false;
        }

        const bool holdHud = !in.playing || popoverOpen || act.uiDown || act.grabDragActive ||
                             scrubActive || in.stutterAlertActive;
        if (!holdHud && (in.nowSec - lastInteractionSec) >= kAutoHideSec) {
            mode = Mode::PlayingBlind;
            popoverOpen = false;
            requireGripRelease = anyGrip;
        }
    }

    void handleSecondaryButton(const StepInput& in, bool anyGrip, StepAction& act) {
        if (secHoldActive) {
            const HandInput& hi = in.hands[secHoldHand];
            if (!hi.active || !hi.secondaryBtn) {
                if (!secHoldFired) {
                    if (mode == Mode::PlayingBlind) {
                        mode = Mode::PlayingHud;
                        popoverOpen = false;
                        lastInteractionSec = in.nowSec;
                        requireGripRelease = anyGrip;
                        act.hudJustOpened = true;
                        act.hapticLight = true;
                    } else if (popoverOpen) {
                        popoverOpen = false;
                        lastInteractionSec = in.nowSec;
                    } else {
                        mode = Mode::PlayingBlind;
                        requireGripRelease = anyGrip;
                    }
                }
                secHoldActive = false;
                secHoldFired = false;
            } else if (!secHoldFired && (in.nowSec - secHoldStartSec) >= kExitHoldSec) {
                secHoldFired = true;
                act.stopToLibrary = true;
                act.hapticLight = true;
            }
            return;
        }
        for (int h = 0; h < 2; h++) {
            const HandInput& hi = in.hands[h];
            if (hi.active && hi.secondaryBtn && !prevSecondary[h]) {
                secHoldActive = true;
                secHoldHand = h;
                secHoldStartSec = in.nowSec;
                secHoldFired = false;
                break;
            }
        }
    }

    void handleStickSeek(const StepInput& in, StepAction& act) {
        if (stickDeflected) {
            const HandInput& hi = in.hands[stickHand];
            if (!hi.active || std::fabs(hi.stickX) < kStickRelease) {
                if (scrubActive) {
                    act.seekAbs = true;
                    act.seekAbsSec = scrubTargetSec;
                    act.hapticLight = true;
                    scrubActive = false;
                } else {
                    act.seekRel = true;
                    act.seekRelSec = static_cast<double>(stickDir) * kTapSeekSec;
                    act.hapticLight = true;
                }
                stickDeflected = false;
                lastInteractionSec = in.nowSec;
                return;
            }
            double held = in.nowSec - stickStartSec;
            if (!scrubActive && held >= kScrubHoldSec) {
                scrubActive = true;
                scrubTargetSec = in.posSec;
            }
            if (scrubActive) {
                double next = scrubTargetSec + static_cast<double>(hi.stickX) * kScrubSpeedSecPerSec * in.dtSec;
                if (next < 0.0) next = 0.0;
                if (in.durSec > 0.0 && next > in.durSec) next = in.durSec;
                scrubTargetSec = next;
                lastInteractionSec = in.nowSec;
            }
            return;
        }
        for (int h = 0; h < 2; h++) {
            const HandInput& hi = in.hands[h];
            if (hi.active && std::fabs(hi.stickX) > kStickEngage) {
                stickDeflected = true;
                stickHand = h;
                stickDir = (hi.stickX > 0.0f) ? 1 : -1;
                stickStartSec = in.nowSec;
                lastInteractionSec = in.nowSec;
                break;
            }
        }
    }
};

}
