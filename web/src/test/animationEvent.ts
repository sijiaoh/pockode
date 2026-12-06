/**
 * jsdom has no `AnimationEvent`, yet its style declarations now carry
 * `WebkitAnimation` (27's did not; 31's do). React-DOM reads both once, when it
 * loads, to pick the event name it listens on: without the constructor it takes
 * a vendor-prefixed property as the sign of an engine that only fires
 * `webkitAnimationEnd`, so every `onAnimationEnd` goes deaf to the unprefixed
 * `animationend` that a browser — and `fireEvent.animationEnd` — sends. Every
 * browser React supports has the constructor and takes the unprefixed name;
 * giving jsdom one puts the tests on that path.
 *
 * Must be evaluated before react-dom is: `setup.ts` imports this first.
 */
if (!("AnimationEvent" in window)) {
	class AnimationEvent extends Event {
		readonly animationName: string;
		readonly elapsedTime: number;
		readonly pseudoElement: string;

		constructor(type: string, init: AnimationEventInit = {}) {
			super(type, init);
			this.animationName = init.animationName ?? "";
			this.elapsedTime = init.elapsedTime ?? 0;
			this.pseudoElement = init.pseudoElement ?? "";
		}
	}
	Object.defineProperty(window, "AnimationEvent", {
		configurable: true,
		writable: true,
		value: AnimationEvent,
	});
}
