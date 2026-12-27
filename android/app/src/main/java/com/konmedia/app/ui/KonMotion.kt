package com.konmedia.app.ui

import android.annotation.SuppressLint
import android.view.MotionEvent
import android.view.View
import android.view.ViewGroup
import android.view.animation.PathInterpolator

/**
 * Restrained UI motion helpers for KON Media.
 * Single easing curve, subtle feedback, no looping or bouncy motion.
 */
object KonMotion {

    private val EASE_STANDARD = PathInterpolator(0.2f, 0f, 0f, 1f)

    /** Smoothly reveal/hide a view with a crisp fade and tiny scale step. */
    fun setVisibleAnimated(view: View, visible: Boolean, durationMs: Long = 160L) {
        if (visible) {
            if (view.visibility == View.VISIBLE && view.alpha >= 0.99f) return
            view.animate().cancel()
            if (view.visibility != View.VISIBLE) {
                view.alpha = 0f
                view.scaleX = 0.96f
                view.scaleY = 0.96f
                view.visibility = View.VISIBLE
            }
            view.animate()
                .alpha(1f)
                .scaleX(1f)
                .scaleY(1f)
                .setDuration(durationMs)
                .setInterpolator(EASE_STANDARD)
                .start()
        } else {
            if (view.visibility == View.GONE) return
            view.animate().cancel()
            view.animate()
                .alpha(0f)
                .scaleX(0.96f)
                .scaleY(0.96f)
                .setDuration((durationMs * 0.75f).toLong().coerceAtLeast(80L))
                .setInterpolator(EASE_STANDARD)
                .withEndAction {
                    view.visibility = View.GONE
                    view.alpha = 1f
                    view.scaleX = 1f
                    view.scaleY = 1f
                }
                .start()
        }
    }

    /** Quiet, single-pass entrance on cold launch. */
    fun animateLaunchEntrance(
        topBar: View,
        searchBar: View?,
        emptyHero: View?,
        bottomDock: View
    ) {
        val density = topBar.resources.displayMetrics.density

        topBar.alpha = 0f
        topBar.animate()
            .alpha(1f)
            .setDuration(200L)
            .setInterpolator(EASE_STANDARD)
            .start()

        searchBar?.let {
            it.alpha = 0f
            it.translationY = 6f * density
            it.animate()
                .alpha(1f)
                .translationY(0f)
                .setStartDelay(30L)
                .setDuration(220L)
                .setInterpolator(EASE_STANDARD)
                .start()
        }

        emptyHero?.let {
            it.alpha = 0f
            it.translationY = 8f * density
            it.animate()
                .alpha(1f)
                .translationY(0f)
                .setStartDelay(60L)
                .setDuration(240L)
                .setInterpolator(EASE_STANDARD)
                .start()
        }

        bottomDock.alpha = 1f
        bottomDock.translationY = 0f
    }

    /** Clean cross-fade with slight vertical settle when switching tabs. */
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
        incoming.translationY = 6f * density
        incoming.visibility = View.VISIBLE
        incoming.animate()
            .alpha(1f)
            .translationY(0f)
            .setDuration(180L)
            .setInterpolator(EASE_STANDARD)
            .start()
    }

    /** Subtle staggered entrance for newly bound list rows. */
    fun animateCardIn(view: View, position: Int, staggerBase: Int = 0) {
        val density = view.resources.displayMetrics.density
        val step = (position - staggerBase).coerceIn(0, 5)
        view.animate().cancel()
        view.alpha = 0f
        view.translationY = 10f * density
        view.animate()
            .alpha(1f)
            .translationY(0f)
            .setStartDelay(step * 28L)
            .setDuration(200L)
            .setInterpolator(EASE_STANDARD)
            .start()
    }

    /** Quiet staggered fade-in for chips in bottom sheets. */
    fun animateChipsIn(group: ViewGroup) {
        for (i in 0 until group.childCount) {
            val child = group.getChildAt(i)
            child.animate().cancel()
            child.alpha = 0f
            child.animate()
                .alpha(1f)
                .setStartDelay(20L + i.coerceAtMost(8) * 18L)
                .setDuration(160L)
                .setInterpolator(EASE_STANDARD)
                .start()
        }
    }

    /** Subtle slide-up reveal for bottom sheets. */
    fun animateSheetIn(root: View) {
        val density = root.resources.displayMetrics.density
        root.alpha = 0f
        root.translationY = 10f * density
        root.animate()
            .alpha(1f)
            .translationY(0f)
            .setDuration(200L)
            .setInterpolator(EASE_STANDARD)
            .start()
    }

    /** Crisp press feedback without bouncy overshoot or consuming clicks. */
    @SuppressLint("ClickableViewAccessibility")
    fun attachPressBounce(vararg views: View, downScale: Float = 0.97f) {
        views.forEach { view ->
            view.setOnTouchListener { v, event ->
                when (event.actionMasked) {
                    MotionEvent.ACTION_DOWN -> {
                        v.animate().cancel()
                        v.animate()
                            .scaleX(downScale)
                            .scaleY(downScale)
                            .setDuration(70L)
                            .setInterpolator(EASE_STANDARD)
                            .start()
                    }
                    MotionEvent.ACTION_UP, MotionEvent.ACTION_CANCEL -> {
                        v.animate().cancel()
                        v.animate()
                            .scaleX(1f)
                            .scaleY(1f)
                            .setDuration(140L)
                            .setInterpolator(EASE_STANDARD)
                            .start()
                    }
                }
                false
            }
        }
    }
}
