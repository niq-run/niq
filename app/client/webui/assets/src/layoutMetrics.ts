// Desktop talk composer sizing. These are deliberately fixed values rather
// than a height measured from the sidebar at runtime: a ResizeObserver-driven
// alignment could briefly report 0/undefined across sidebar remounts or
// section toggles, dropping the composer to its old fallback height and
// letting drags shrink past the collapsed line.
//
// The swapped sidebar's collapsed bottom section (project views + resources
// below the worker selector) puts its divider line 146px above the bottom of
// the window: collapsed band 89px (divider 17 + 8/8 margins, headers 20 and
// 20 + 16 margin) + footer 41px + footer top margin 16px + root bottom
// padding 16px - divider top inset 16px = 146px. The composer panel's top
// border sits the same distance from the bottom: editor 103 + chrome 43 = 146.
// Keep these in sync with Sidebar's footer/section metrics.
export const TALK_COMPOSER_CHROME_H = 43
export const TALK_COMPOSER_PANEL_H = 146
export const TALK_COMPOSER_EDITOR_H = TALK_COMPOSER_PANEL_H - TALK_COMPOSER_CHROME_H
