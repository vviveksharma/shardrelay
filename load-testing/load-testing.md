To properly stress-test your RAG pipeline and calculate reliable p50, p90, and p95 latency and accuracy metrics, you need a benchmark dataset that mirrors real-world query distributions—not just simple single-chunk lookups.

Below is a stratified 50-question evaluation suite built directly from. It is split across five retrieval categories so you can isolate where latency spikes or accuracy degrades:

* **Category 1 (Q1–Q15): Direct Single-Chunk Fact Retrieval** — Tests baseline speed and precision on explicit metadata, definitions, and scores.
* **Category 2 (Q16–Q30): Section-Specific Strategy & Nuance** — Tests whether your retriever separates nearly identical structural templates across the five test sections without bleeding strategies from one section into another.
* **Category 3 (Q31–Q40): Multi-Hop & Cross-Section Synthesis** — Forces the retriever to pull and compare chunks across multiple pages (high latency and context-window stress test).
* **Category 4 (Q41–Q45): Semantic Paraphrasing & Ambiguous Phrasing** — Tests embedding quality when user queries do not share exact keywords with the document.
* **Category 5 (Q46–Q50): Adversarial & Out-of-Scope Abstention** — Tests hallucination resistance when asked about things absent from the PDF (such as raw percentile numbers, which this qualitative report omits).

---

### Category 1: Direct Single-Chunk Fact Retrieval (Q1–Q15)

1. Who is the candidate named in this General Intelligence Assessment report?
2. What is the date listed on the cover page of the report?
3. Which organization owns the copyright to this GIA report, and what copyright year range is stated?
4. What is the confidentiality classification printed on the cover page?
5. What are the five main aptitude areas measured by the Thomas International GIA?
6. What two factors are GIA tests scored on, and how do they compare in importance?
7. What should a candidate do if a specific factor negatively affected their performance so the scores do not reflect their true ability?
8. What type of task is the GIA Reasoning test, and what cognitive ability does it measure?
9. How does the report describe the candidate's performance on the Reasoning test compared to the majority of people?
10. What specific task is used to measure Perceptual Speed in the GIA?
11. How does the candidate's Perceptual Speed performance compare to the majority of people?
12. How is numerical reasoning measured in the GIA Number Speed & Accuracy test?
13. How is vocabulary measured in the GIA Word Meaning test?
14. What type of task is the GIA Spatial Visualisation test, and what types of reasoning does it measure?
15. Who should the candidate contact if they have questions about how the information in the report will be used?

### Category 2: Section-Specific Strategy & Nuance (Q16–Q30)

16. What does the report recommend doing before presentations, discussions, or negotiations to improve Reasoning effectiveness?
17. According to the Reasoning section, how should the candidate handle people who process verbal information faster than they do?
18. According to the Reasoning section, what strategy helps when working with people who process verbal information slower?
19. Why does the Perceptual Speed section warn the candidate to double-check their work at least once?
20. When someone takes longer to spot errors in information, what does the Perceptual Speed section remind the candidate not to assume?
21. Under what condition do people make more errors according to the Perceptual Speed section, and what should the candidate do when working with others?
22. What tools does the Number Speed & Accuracy section suggest creating to reduce reliance on mental arithmetic?
23. How can the candidate help themselves process numerical information faster when others are quicker with quantitative concepts?
24. How should the candidate present quantitative concepts to make them more accessible to people who process numbers slower?
25. How does the candidate's Word Meaning performance compare to the majority of people?
26. What advantage does the candidate's communication style offer when collaborating with people who use heavy technical language?
27. According to the Word Meaning section, what should the candidate ask for when working with others to avoid misinterpreting ambiguous instructions?
28. How does the candidate's Spatial Visualisation ability compare to the majority of people, and what types of visual materials will take them longer to interpret?
29. What should the candidate request alongside diagrams and charts to make unfamiliar visual information easier to interpret?
30. What habit does the Spatial Visualisation section recommend when interpreting highly visual information to verify understanding?

### Category 3: Multi-Hop & Cross-Section Synthesis (Q31–Q40)

31. Across all five GIA tests, in which single area did the candidate score higher than the majority of people?
32. In which two GIA aptitude areas did the candidate perform on par with ("similar to" or "as fast as") the majority of people?
33. In which two GIA aptitude areas did the candidate score lower than the majority of people?
34. Compare the advice regarding "charts, graphs, and tables" in the Number Speed & Accuracy section versus the Spatial Visualisation section—why is there a tension between them for this candidate?
35. How do the communication strengths noted in the Word Meaning section complement or contrast with the verbal processing limits noted in the Reasoning section?
36. Which two tests both involve speed-related trade-offs where the candidate either works faster than most or needs extra time compared to most?
37. Summarize every recommendation in the report that involves asking colleagues or presenters to change how they share information with the candidate.
38. List all five GIA tests alongside the specific stimulus or item type used in each test (e.g., symbols, numbers, letters).
39. According to the introductory page, why does the report state there are "no good or bad profiles" based on GIA scores?
40. What additional personal factors does the report state must be considered alongside GIA aptitudes and abilities?

### Category 4: Semantic Paraphrasing & Ambiguous Phrasing (Q41–Q45)

41. Is Vivek good at proofreading spreadsheets and spotting typos quickly? *(Tests mapping "proofreading/typos" to Perceptual Speed)*
42. Will Vivek struggle with reading complex architectural drawings or floor plans? *(Tests mapping "architectural drawings/floor plans" to Spatial Visualisation / blueprints)*
43. Does the candidate tend to use fancy jargon or simple everyday language when speaking? *(Tests mapping "fancy jargon/everyday language" to Word Meaning)*
44. Can Vivek do basic mental math in his head as well as an average person? *(Tests mapping "mental math" to Number Speed & Accuracy)*
45. Why might Vivek accidentally let a sloppy mistake slip through even though he is great at catching errors? *(Tests mapping "sloppy mistake" to "complacency" in Perceptual Speed)*

### Category 5: Adversarial & Out-of-Scope Abstention (Q46–Q50)

46. What exact percentile score or sten score did Vivek achieve on the Perceptual Speed test? *(Must abstain: report contains qualitative comparisons only, no numeric scores)*
47. How many total questions did Vivek answer correctly vs. incorrectly across the five tests? *(Must abstain: raw item counts are not in the document)*
48. Which specific job role or company is Vivek applying for based on this assessment? *(Must abstain: no job title or employer is named)*
49. How long in minutes did Vivek take to complete the entire GIA assessment? *(Must abstain: completion time is not recorded)*
50. What is Vivek's overall composite IQ score according to Thomas International? *(Must abstain: GIA does not report an IQ score in this document)*



---

### Quick Tip for Running Your Latency Benchmarks

Because all 50 questions target a single 8-page document (~1,600 words), **vector search time will be near-constant (~5–15ms)**, meaning your **p50 vs. p95 latency spread will almost entirely reflect LLM prefill + output token generation length**. To get an accurate p95 measurement:

* Run **Category 3 (Q31–Q40)** concurrently under load—those questions retrieve the highest number of chunks and generate the longest answers, which is where your p95 tail latency will live.
* Log **Time-to-First-Token (TTFT)** separately from **Total Generation Time** so you can tell whether a p95 spike came from slow retrieval/reranking or a verbose model response.


Set `RAG_API_KEY` in the environment before running `load-testing.py` (never commit keys to this file).