import {
	QueryClient,
	QueryClientProvider,
	useQuery,
} from "@tanstack/react-query";
import { render, screen, waitFor } from "@testing-library/react";
import { describe, expect, it, vi } from "vitest";
import { contentsQueryKey } from "../../hooks/useContents";
import type { FileContent } from "../../types/contents";
import { getImageSource } from "../../utils/fileView";
import ImagePreview from "./ImagePreview";

// Images loaded by a real `<img>` from `/api/raw` (`vitest.rawPages.ts`), so
// what is under test is what an engine reports for each answer: whether
// `onerror` fires, and what the probe behind it then reads.

const PATH = "media/shot.png";

function description(rawPath: string): FileContent {
	return {
		name: "shot.png",
		type: "file",
		path: PATH,
		size: 68,
		mime: "image/png",
		content: "",
		encoding: "http",
		raw_path: rawPath,
	};
}

/** Files' own shape: the preview drawn from the cached description. */
function Described() {
	const { data } = useQuery<FileContent>({
		queryKey: contentsQueryKey(PATH),
		queryFn: () => describeFile(),
	});
	if (!data) return null;
	return (
		<ImagePreview
			source={getImageSource(data, { kind: "file", path: PATH })}
			fileName="shot.png"
			mime={data.mime}
			size={data.size}
		/>
	);
}

let describeFile = vi.fn<() => Promise<FileContent>>();

function renderDescribed(...rawPaths: string[]) {
	describeFile = vi.fn<() => Promise<FileContent>>();
	for (const path of rawPaths) {
		describeFile.mockResolvedValueOnce(description(path));
	}
	render(
		<QueryClientProvider client={new QueryClient()}>
			<Described />
		</QueryClientProvider>,
	);
}

async function loaded() {
	const image = await screen.findByRole("img", { name: "shot.png" });
	await waitFor(() =>
		expect(
			screen.getByRole("button", { name: "View full screen" }),
		).toBeInTheDocument(),
	);
	return image as HTMLImageElement;
}

describe("ImagePreview from a raw URL", () => {
	it("loads the image straight from the URL, and cannot be dragged out", async () => {
		renderDescribed("/api/raw/c1/media/shot.png?v=1-44");

		const image = await loaded();

		expect(image.naturalWidth).toBeGreaterThan(0);
		expect(new URL(image.src).pathname).toBe("/api/raw/c1/media/shot.png");
		expect(image.draggable).toBe(false);
	});

	it("tells bytes that do not decode from bytes it could not read", async () => {
		renderDescribed("/api/raw/c1/site/own.js");

		expect(
			await screen.findByText("Image can't be displayed"),
		).toBeInTheDocument();
	});

	it("says at once why a refused read failed", async () => {
		renderDescribed("/api/raw/c1/media/gone.png");

		expect(await screen.findByText("Couldn't load image")).toBeInTheDocument();
		expect(describeFile).toHaveBeenCalledTimes(1);
	});

	it("asks for the description again when the server forgot the capability", async () => {
		renderDescribed(
			"/api/raw/dead/media/shot.png?v=1-44",
			"/api/raw/c2/media/shot.png?v=1-44",
		);

		const image = await loaded();

		expect(new URL(image.src).pathname).toBe("/api/raw/c2/media/shot.png");
		expect(describeFile).toHaveBeenCalledTimes(2);
	});
});
