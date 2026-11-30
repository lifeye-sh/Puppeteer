import {createContext} from 'react';

export type ManualTopic = {chapter: string; title: string};
export type ManualQuestionHandle = {askAbout: (topic: ManualTopic) => void};
export const AskManualContext = createContext<ManualQuestionHandle['askAbout'] | null>(null);
