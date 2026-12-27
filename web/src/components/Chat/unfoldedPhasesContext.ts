import {
	createContext,
	useCallback,
	useContext,
	useMemo,
	useState,
} from "react";

/**
 * How many agents each unfolded workflow phase card lists, by launch and phase,
 * held above the cards so that one drawn again stays as the user left it.
 * `MessageList` owns it; outside a transcript a card holds its own.
 */
interface UnfoldedPhases {
	shown: ReadonlyMap<string, number>;
	setShown: (phaseKey: string, count: number) => void;
}

export const UnfoldedPhasesContext = createContext<UnfoldedPhases | null>(null);

export function useUnfoldedPhasesValue(): UnfoldedPhases {
	const [shown, setMap] = useState<ReadonlyMap<string, number>>(new Map());
	const setShown = useCallback((phaseKey: string, count: number) => {
		setMap((current) => {
			const next = new Map(current);
			if (count > 0) next.set(phaseKey, count);
			else next.delete(phaseKey);
			return next;
		});
	}, []);
	return useMemo(() => ({ shown, setShown }), [shown, setShown]);
}

/** How many agents the card lists, 0 while folded, and how to change it. */
export function useUnfoldedPhase(
	phaseKey: string,
): [number, (count: number) => void] {
	const own = useUnfoldedPhasesValue();
	const { shown, setShown } = useContext(UnfoldedPhasesContext) ?? own;
	return [
		shown.get(phaseKey) ?? 0,
		(count: number) => setShown(phaseKey, count),
	];
}
