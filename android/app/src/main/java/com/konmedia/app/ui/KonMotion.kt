package com.konmedia.app.ui

import android.animation.AnimatorSet
import android.animation.ObjectAnimator
import android.animation.ValueAnimator
import android.annotation.SuppressLint
import android.view.MotionEvent
import android.view.View
import android.view.ViewGroup
import android.view.animation.OvershootInterpolator
import android.view.animation.PathInterpolator

/**
 * Lightweight, hardware-accelerated UI motion helpers for KON Media.
 * Pure visual polish — touches zero download/engine state.
 */
object KonMotion {

    private val EASE_OUT_QUINT = PathInterpolator(0.22f, 1f, 0.36f, 1f)
    private val SPRING_SOFT = OvershootInterpolator(1.15f)

    /** Smoothly reveal/hide a view with fade + gentle scale instead of a hard pop. */
    fun setVisibleAnimated(view: View, visible: Boolean, durationMs: Long = 180L) {
        if (visible) {
            if (view.visibility == View.VISIBLE && view.alpha >= 0.99f) return
            view.animate().cancel()
            if (view.visibility != View.VISIBLE) {
                view.alpha = 0f
                view.scaleX = 0.88f
                view.scaleY = 0.88f
                view.visibility = View.VISIBLE
            }
            view.animate()
                .alpha(1f)
                .scaleX(1f)
                .scaleY(1f)
                .setDuration(durationMs)
                .setInterpolator(EASE_OUT_QUINT)
                .start()
        } else {
            if (view.visibility == View.GONE) return
            view.animate().cancel()
            view.animate()
                .alpha(0f)
                .scaleX(0.88f)
                .scaleY(0.88f)
                .setDuration((durationMs * 0.75f).toLong().coerceAtLeast(90L))
                .setInterpolator(EASE_OUT_QUINT)
                .withEndAction {
                    view.visibility = View.GONE
                    view.alpha = 1f
                    view.scaleX = 1f
                    view.scaleY = 1f
                }
                .start()
        }
    }

    /** Crisp choreographed entrance for main chrome on cold launch. */
    fun animateLaunchEntrance(
        topBar: View,
        searchBar: View?,
        emptyHero: View?,
        bottomDock: View
    ) {
        val density = topBar.resources.displayMetrics.density

        topBar.alpha = 0f
        topBar.translationY = -10f * density
        topBar.animate()
            .alpha(1f)
            .translationY(0f)
            .setDuration(320L)
            .setInterpolator(EASE_OUT_QUINT)
            .start()

        searchBar?.let {
            it.alpha = 0f
            it.translationY = 14f * density
            it.animate()
                .alpha(1f)
                .translationY(0f)
                .setStartDelay(55L)
                .setDuration(360L)
                .setInterpolator(EASE_OUT_QUINT)
                .start()
        }

        emptyHero?.let {
            it.alpha = 0f
            it.scaleX = 0.94f
            it.scaleY = 0.94f
            it.translationY = 16f * density
            it.animate()
                .alpha(1f)
                .scaleX(1f)
                .scaleY(1f)
                .translationY(0f)
                .setStartDelay(110L)
                .setDuration(420L)
                .setInterpolator(EASE_OUT_QUINT)
                .start()
        }

        bottomDock.alpha = 0f
        bottomDock.translationY = 34f * density
        bottomDock.animate()
            .alpha(1f)
            .translationY(0f)
            .setStartDelay(120L)
            .setDuration(420L)
            .setInterpolator(EASE_OUT_QUINT)
            .start()
    }

    /** Smooth cross-fade + vertical drift when switching tabs. */
    fun animateTabSwitch(incoming: View, others: List<View>) {
        val density = incoming.resources.displayMetrics.density
        others.forEach { view ->
            if (view !== incoming) {
                view.animate().cancel()
                view.visibility = View.GONE
                view.alpha = 1f
                view.translationY = 0f
            }
        }

        incoming.animate().cancel()
        incoming.alpha = 0f
        incoming.translationY = 12f * density
        incoming.visibility = View.VISIBLE
        incoming.animate()
            .alpha(1f)
            .translationY(0f)
            .setDuration(240L)
            .setInterpolator(EASE_OUT_QUINT)
            .start()
    }

    /** Staggered glide-in animation for newly bound RecyclerView cards. */
    fun animateCardIn(view: View, position: Int, staggerBase: Int = 0) {
        val density = view.resources.displayMetrics.density
        val step = (position - staggerBase).coerceIn(0, 6)
        view.animate().cancel()
        view.alpha = 0f
        view.translationY = 18f * density
        view.scaleX = 0.975f
        view.scaleY = 0.975f
        view.animate()
            .alpha(1f)
            .translationY(0f)
            .scaleX(1f)
            .scaleY(1f)
            .setStartDelay(step * 40L)
            .setDuration(300L)
            .setInterpolator(EASE_OUT_QUINT)
            .start()
    }

    /** Gentle pop-in stagger for chips inside format/settings bottom sheets. */
    fun animateChipsIn(group: ViewGroup) {
        for (i in 0 until group.childCount) {
            val child = group.getChildAt(i)
            child.animate().cancel()
            child.alpha = 0f
            child.scaleX = 0.88f
            child.scaleY = 0.88f
            child.animate()
                .alpha(1f)
                .scaleX(1f)
                .scaleY(1f)
                .setStartDelay(45L + i.coerceAtMost(8) * 32L)
                .setDuration(260L)
                .setInterpolator(SPRING_SOFT)
                .start()
        }
    }

    /** Smooth entrance for bottom sheet root content. */
    fun animateSheetIn(root: View) {
        val density = root.resources.displayMetrics.density
        root.alpha = 0f
        root.translationY = 16f * density
        root.animate()
            .alpha(1f)
            .translationY(0f)
            .setDuration(260L)
            .setInterpolator(EASE_OUT_QUINT)
            .start()
    }

    /** Subtle springy bounce on tap without consuming the click event. */
    @SuppressLint("ClickableViewAccessibility")
    fun attachPressBounce(vararg views: View, downScale: Float = 0.955f) {
        views.forEach { view ->
            view.setOnTouchListener { v, event ->
                when (event.actionMasked) {
                    MotionEvent.ACTION_DOWN -> {
                        v.animate().cancel()
                        v.animate()
                            .scaleX(downScale)
                            .scaleY(downScale)
                            .setDuration(80L)
                            .setInterpolator(EASE_OUT_QUINT)
                            .start()
                    }
                    MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL -> {
                        v.animate().cancel()
                        v.animate()
                            .scaleX(1f)
                            .scaleY(1f)
                            .setDuration(200L)
                            .setInterpolator(SPRING_SOFT)
                            .start()
                    }
                }
                false
            }
        }
    }

    /** Create an infinite subtle breathing float animation for an emblem view. */
    fun createFloatAnimator(view: View): ObjectAnimator {
        val density = view.resources.displayMetrics.density
        return ObjectAnimator.ofFloat(view, View.TRANSLATION_Y, 0f, -5.5f * density, 0f).apply {
            duration = 2800L
            repeatCount = ValueAnimator.INFINITE
            interpolator = PathInterpolator(0.42f, 0f, 0.58f, 1f)
        }
    }

    /** Create an infinite subtle pulse animation for the red update dot. */
    fun createPulseAnimator(view: View): AnimatorSet {
        val sx = ObjectAnimator.ofFloat(view, View.SCALE_X, 1f, 1.38f, 1f).apply {
            duration = 1450L
            repeatCount = ValueAnimator.INFINITE
        }
        val sy = ObjectAnimator.ofFloat(view, View.SCALE_Y, 1f, 1.38f, 1f).apply {
            duration = 1450L
            repeatCount = ValueAnimator.INFINITE
        }
        val al = ObjectAnimator.ofFloat(view, View.ALPHA, 1f, 0.52f, 1f).apply {
            duration = 1450L
            repeatCount = ValueAnimator.INFINITE
        }
        return AnimatorSet().apply {
            playTogether(sx, sy, al)
            interpolator = PathInterpolator(0.42f, 0f, 0.58f, 1f)
        }
    }
}
